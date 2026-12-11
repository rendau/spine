package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	localConstant "github.com/rendau/spine/internal/service/k8s/service/constant"
	localModel "github.com/rendau/spine/internal/service/k8s/service/model"
)

type sliceData struct {
	svcKey string           // "namespace/service"
	ips    []string         // Ready && !Terminating PodIPs
	ports  map[string]int32 // portName -> container targetPort
}

type svcSlicesView struct {
	ips    []string
	slices []sliceData
}

type endpointsIndex struct {
	mu           sync.Mutex
	slicesByName map[string]sliceData       // "namespace/sliceName" -> sliceData
	slicesBySvc  map[string]map[string]bool // "namespace/service" -> set("namespace/sliceName")
}

func newEndpointsIndex() *endpointsIndex {
	return &endpointsIndex{
		slicesByName: make(map[string]sliceData),
		slicesBySvc:  make(map[string]map[string]bool),
	}
}

func (idx *endpointsIndex) Reset(items []localModel.EndpointSliceItemRep) map[string]svcSlicesView {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	clear(idx.slicesByName)
	clear(idx.slicesBySvc)

	for i := range items {
		idx.upsertLocked(&items[i])
	}
	return idx.snapshotLocked()
}

func (idx *endpointsIndex) Upsert(item *localModel.EndpointSliceItemRep) map[string]svcSlicesView {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.upsertLocked(item)
	return idx.snapshotLocked()
}

func (idx *endpointsIndex) Delete(item *localModel.EndpointSliceItemRep) map[string]svcSlicesView {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if item == nil || item.Metadata.Namespace == "" || item.Metadata.Name == "" {
		return idx.snapshotLocked()
	}
	sliceKey := strings.ToLower(item.Metadata.Namespace + "/" + item.Metadata.Name)
	if prev, ok := idx.slicesByName[sliceKey]; ok {
		delete(idx.slicesByName, sliceKey)
		if set := idx.slicesBySvc[prev.svcKey]; set != nil {
			delete(set, sliceKey)
			if len(set) == 0 {
				delete(idx.slicesBySvc, prev.svcKey)
			}
		}
	}
	return idx.snapshotLocked()
}

func (idx *endpointsIndex) upsertLocked(item *localModel.EndpointSliceItemRep) {
	if item == nil || item.Metadata.Namespace == "" || item.Metadata.Name == "" {
		return
	}
	svcName := strings.TrimSpace(item.Metadata.Labels[localConstant.LabelServiceName])
	sliceKey := strings.ToLower(item.Metadata.Namespace + "/" + item.Metadata.Name)

	if prev, ok := idx.slicesByName[sliceKey]; ok {
		if set := idx.slicesBySvc[prev.svcKey]; set != nil {
			delete(set, sliceKey)
			if len(set) == 0 {
				delete(idx.slicesBySvc, prev.svcKey)
			}
		}
		delete(idx.slicesByName, sliceKey)
	}

	if svcName == "" {
		return
	}
	svcKey := strings.ToLower(item.Metadata.Namespace + "/" + svcName)
	readyIPs := extractReadyEndpointIPs(item)
	portMap := extractEndpointSlicePorts(item)

	idx.slicesByName[sliceKey] = sliceData{
		svcKey: svcKey,
		ips:    readyIPs,
		ports:  portMap,
	}
	if idx.slicesBySvc[svcKey] == nil {
		idx.slicesBySvc[svcKey] = make(map[string]bool, 1)
	}
	idx.slicesBySvc[svcKey][sliceKey] = true
}

func (idx *endpointsIndex) snapshotLocked() map[string]svcSlicesView {
	out := make(map[string]svcSlicesView, len(idx.slicesBySvc))
	for svcKey, sliceSet := range idx.slicesBySvc {
		var mergedIPs []string
		slicesList := make([]sliceData, 0, len(sliceSet))
		for sliceKey := range sliceSet {
			sd := idx.slicesByName[sliceKey]
			if len(sd.ips) == 0 {
				continue
			}
			mergedIPs = append(mergedIPs, sd.ips...)
			slicesList = append(slicesList, sd)
		}
		if len(mergedIPs) == 0 {
			continue
		}
		slices.Sort(mergedIPs)
		mergedIPs = slices.Compact(mergedIPs)
		out[svcKey] = svcSlicesView{
			ips:    mergedIPs,
			slices: slicesList,
		}
	}
	return out
}

func extractEndpointSlicePorts(es *localModel.EndpointSliceItemRep) map[string]int32 {
	if len(es.Ports) == 0 {
		return nil
	}
	m := make(map[string]int32, len(es.Ports))
	for _, p := range es.Ports {
		if p.Port == nil || *p.Port <= 0 {
			continue
		}
		if p.Protocol != nil && *p.Protocol != "" && !strings.EqualFold(*p.Protocol, "TCP") {
			continue
		}
		name := ""
		if p.Name != nil {
			name = strings.ToLower(strings.TrimSpace(*p.Name))
		}
		m[name] = *p.Port
	}
	return m
}

func resolveSliceTargetPort(ports map[string]int32, portName string, hasPortName bool, servicePort int32) int32 {
	if len(ports) == 0 {
		return servicePort
	}
	if hasPortName {
		if tp, ok := ports[portName]; ok && tp > 0 {
			return tp
		}
	}
	if len(ports) == 1 {
		for _, tp := range ports {
			if tp > 0 {
				return tp
			}
		}
	}
	for _, tp := range ports {
		if tp == servicePort {
			return tp
		}
	}
	return servicePort
}

func buildResolvedEndpoints(view svcSlicesView, svcPorts map[int32]string, servicePort int32) []string {
	if len(view.slices) == 0 {
		return nil
	}
	var portName string
	var hasPortName bool
	if svcPorts != nil {
		portName, hasPortName = svcPorts[servicePort]
	}

	var addrs []string
	for _, sd := range view.slices {
		tp := resolveSliceTargetPort(sd.ports, portName, hasPortName, servicePort)
		if tp <= 0 {
			continue
		}
		tpStr := strconv.Itoa(int(tp))
		for _, ip := range sd.ips {
			addrs = append(addrs, net.JoinHostPort(ip, tpStr))
		}
	}
	if len(addrs) == 0 {
		return nil
	}
	slices.Sort(addrs)
	return slices.Compact(addrs)
}

func extractReadyEndpointIPs(es *localModel.EndpointSliceItemRep) []string {
	var out []string
	for _, ep := range es.Endpoints {
		if ep.Conditions.Ready != nil && !*ep.Conditions.Ready {
			continue
		}
		if ep.Conditions.Terminating != nil && *ep.Conditions.Terminating {
			continue
		}
		for _, raw := range ep.Addresses {
			addr, err := netip.ParseAddr(strings.TrimSpace(raw))
			if err != nil {
				continue
			}
			out = append(out, addr.Unmap().String())
		}
	}
	return out
}

func (s *Service) watchEndpointSlicesLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		rv, err := s.listAllEndpointSlices(ctx)
		if err != nil {
			s.endpointsConnected.Store(false)
			if ctx.Err() != nil {
				return
			}
			slog.Warn("k8s list endpointslices failed", "error", err)
			if !sleepWithCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}

		backoff = time.Second
		s.endpointsConnected.Store(true)

		watchErr := s.streamEndpointSlicesWatch(ctx, rv)
		if ctx.Err() != nil {
			return
		}
		if watchErr != nil {
			slog.Debug("k8s endpointslices watch stream ended, re-listing", "error", watchErr)
		}
		if !sleepWithCtx(ctx, 300*time.Millisecond) {
			return
		}
	}
}

func (s *Service) listAllEndpointSlices(ctx context.Context) (string, error) {
	var rep localModel.EndpointSliceListRep
	if _, err := s.sendRequest(ctx, http.MethodGet, "/apis/discovery.k8s.io/v1/endpointslices", nil, &rep); err != nil {
		return "", fmt.Errorf("list endpointslices: %w", err)
	}
	snap := s.endpointsIdx.Reset(rep.Items)
	s.podsByService.Store(&snap)
	return rep.Metadata.ResourceVersion, nil
}

func (s *Service) streamEndpointSlicesWatch(ctx context.Context, resourceVersion string) error {
	path := "/apis/discovery.k8s.io/v1/endpointslices?watch=true&allowWatchBookmarks=true&timeoutSeconds=300"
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
			var es localModel.EndpointSliceItemRep
			if err = json.Unmarshal(ev.Object, &es); err != nil {
				continue
			}
			snap := s.endpointsIdx.Upsert(&es)
			s.podsByService.Store(&snap)
		case "DELETED":
			var es localModel.EndpointSliceItemRep
			if err = json.Unmarshal(ev.Object, &es); err != nil {
				continue
			}
			snap := s.endpointsIdx.Delete(&es)
			s.podsByService.Store(&snap)
		case "ERROR":
			var st localModel.StatusRep
			_ = json.Unmarshal(ev.Object, &st)
			return fmt.Errorf("watch endpointslices error %d (%s): %s", st.Code, st.Reason, st.Message)
		case "BOOKMARK":
		}
	}
	return nil
}
