package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	localConstant "github.com/rendau/spine/internal/service/k8s/service/constant"
	localModel "github.com/rendau/spine/internal/service/k8s/service/model"
)

type podOwnerEntry struct {
	uid    string
	caller string
}

type podsIndex struct {
	mu      sync.Mutex
	byIP    map[string]podOwnerEntry // PodIP -> {UID, caller}
	ipsByID map[string][]string      // PodUID -> []PodIP
}

func newPodsIndex() *podsIndex {
	return &podsIndex{
		byIP:    make(map[string]podOwnerEntry),
		ipsByID: make(map[string][]string),
	}
}

func (idx *podsIndex) Reset(items []localModel.PodItemRep) map[string]string {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	clear(idx.byIP)
	clear(idx.ipsByID)

	for i := range items {
		idx.upsertLocked(&items[i])
	}
	return idx.snapshotLocked()
}

func (idx *podsIndex) Upsert(pod *localModel.PodItemRep) map[string]string {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.upsertLocked(pod)
	return idx.snapshotLocked()
}

func (idx *podsIndex) Delete(pod *localModel.PodItemRep) map[string]string {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	uid := pod.Metadata.UID
	if uid == "" {
		return idx.snapshotLocked()
	}

	// Удаляем только те IP, которые всё ещё принадлежат ЭТОМУ UID (защита от гонки переиспользования IP новым подом)
	for _, ip := range idx.ipsByID[uid] {
		if cur, ok := idx.byIP[ip]; ok && cur.uid == uid {
			delete(idx.byIP, ip)
		}
	}
	for _, ip := range extractPodIPs(pod) {
		if cur, ok := idx.byIP[ip]; ok && cur.uid == uid {
			delete(idx.byIP, ip)
		}
	}
	delete(idx.ipsByID, uid)

	return idx.snapshotLocked()
}

func (idx *podsIndex) upsertLocked(pod *localModel.PodItemRep) {
	if pod == nil || pod.Metadata.UID == "" {
		return
	}
	uid := pod.Metadata.UID

	// Поды с hostNetwork == true игнорируются, чтобы IP ноды не приписывался одному демону
	if pod.Spec.HostNetwork {
		for _, oldIP := range idx.ipsByID[uid] {
			if cur, ok := idx.byIP[oldIP]; ok && cur.uid == uid {
				delete(idx.byIP, oldIP)
			}
		}
		delete(idx.ipsByID, uid)
		return
	}

	// Очищаем прежние IP этого UID, если они поменялись
	for _, oldIP := range idx.ipsByID[uid] {
		if cur, ok := idx.byIP[oldIP]; ok && cur.uid == uid {
			delete(idx.byIP, oldIP)
		}
	}

	ips := extractPodIPs(pod)
	if len(ips) == 0 {
		delete(idx.ipsByID, uid)
		return
	}

	caller := inferPodServiceName(pod)
	if caller == "" {
		return
	}

	idx.ipsByID[uid] = ips
	for _, ip := range ips {
		idx.byIP[ip] = podOwnerEntry{
			uid:    uid,
			caller: caller,
		}
	}
}

func (idx *podsIndex) snapshotLocked() map[string]string {
	snap := make(map[string]string, len(idx.byIP))
	for ip, entry := range idx.byIP {
		snap[ip] = entry.caller
	}
	return snap
}

func extractPodIPs(pod *localModel.PodItemRep) []string {
	out := make([]string, 0, 2)
	addIP := func(raw string) {
		addr, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil {
			return
		}
		norm := addr.Unmap().String()
		for _, existing := range out {
			if existing == norm {
				return
			}
		}
		out = append(out, norm)
	}

	for _, item := range pod.Status.PodIPs {
		addIP(item.IP)
	}
	if pod.Status.PodIP != "" {
		addIP(pod.Status.PodIP)
	}
	return out
}

func inferPodServiceName(pod *localModel.PodItemRep) string {
	labels := pod.Metadata.Labels
	if v := strings.TrimSpace(labels[localConstant.LabelAppK8sName]); v != "" {
		return v
	}
	if v := strings.TrimSpace(labels[localConstant.LabelApp]); v != "" {
		return v
	}

	for _, owner := range pod.Metadata.OwnerReferences {
		name := strings.TrimSpace(owner.Name)
		if name == "" {
			continue
		}
		switch owner.Kind {
		case "ReplicaSet":
			if hash := strings.TrimSpace(labels[localConstant.LabelPodTemplateHash]); hash != "" {
				if base, ok := strings.CutSuffix(name, "-"+hash); ok && base != "" {
					return base
				}
			}
			return stripReplicaSetHash(name)
		case "StatefulSet", "DaemonSet", "Deployment", "Job":
			return name
		}
	}

	return strings.TrimSpace(pod.Metadata.Name)
}

func stripReplicaSetHash(rsName string) string {
	idx := strings.LastIndexByte(rsName, '-')
	if idx <= 0 {
		return rsName
	}
	suffix := rsName[idx+1:]
	if len(suffix) >= 8 && len(suffix) <= 10 && isLowerAlnum(suffix) {
		return rsName[:idx]
	}
	return rsName
}

func isLowerAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func (s *Service) watchPodsLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		rv, err := s.listAllPods(ctx)
		if err != nil {
			s.podsConnected.Store(false)
			if ctx.Err() != nil {
				return
			}
			slog.Warn("k8s list pods failed", "error", err)
			if !sleepWithCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}

		backoff = time.Second
		s.podsConnected.Store(true)

		watchErr := s.streamPodsWatch(ctx, rv)
		if ctx.Err() != nil {
			return
		}
		if watchErr != nil {
			slog.Debug("k8s pods watch stream ended, re-listing", "error", watchErr)
		}
		if !sleepWithCtx(ctx, 300*time.Millisecond) {
			return
		}
	}
}

func (s *Service) listAllPods(ctx context.Context) (string, error) {
	var rep localModel.PodListRep
	if _, err := s.sendRequest(ctx, http.MethodGet, "/api/v1/pods", nil, &rep); err != nil {
		return "", fmt.Errorf("list pods: %w", err)
	}
	snap := s.podsIdx.Reset(rep.Items)
	s.callersByIP.Store(&snap)
	return rep.Metadata.ResourceVersion, nil
}

func (s *Service) streamPodsWatch(ctx context.Context, resourceVersion string) error {
	path := "/api/v1/pods?watch=true&allowWatchBookmarks=true&timeoutSeconds=300"
	if resourceVersion != "" {
		path += "&resourceVersion=" + resourceVersion
	}

	body, err := s.openWatchStream(ctx, path)
	if err != nil {
		return err
	}
	defer body.Close()

	dec := json.NewDecoder(body)
	for dec.More() {
		var ev localModel.WatchEventRep
		if err = dec.Decode(&ev); err != nil {
			return err
		}
		switch ev.Type {
		case "ADDED", "MODIFIED":
			var pod localModel.PodItemRep
			if err = json.Unmarshal(ev.Object, &pod); err != nil {
				continue
			}
			snap := s.podsIdx.Upsert(&pod)
			s.callersByIP.Store(&snap)
		case "DELETED":
			var pod localModel.PodItemRep
			if err = json.Unmarshal(ev.Object, &pod); err != nil {
				continue
			}
			snap := s.podsIdx.Delete(&pod)
			s.callersByIP.Store(&snap)
		case "ERROR":
			var st localModel.StatusRep
			_ = json.Unmarshal(ev.Object, &st)
			return fmt.Errorf("watch pods error %d (%s): %s", st.Code, st.Reason, st.Message)
		case "BOOKMARK":
		}
	}
	return nil
}
