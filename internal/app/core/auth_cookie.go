package core

import (
	"context"
	"net/http"
	"net/textproto"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/protobuf/proto"

	"github.com/rendau/spine/internal/constant"
)

// AuthCookieMiddleware на входе в сервис перекладывает токен из куки в Authorization запроса,
// если заголовка нет: grpc-gateway передаёт Authorization в metadata, interceptor сессии не меняется.
func AuthCookieMiddleware(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			if c, err := r.Cookie(constant.AuthCookieName); err == nil && c.Value != "" {
				r.Header.Set("Authorization", "Bearer "+c.Value)
			}
		}
		h.ServeHTTP(w, r)
	})
}

// AuthCookieForwardResponse превращает grpc-заголовок constant.AuthCookieMdKey в куку ответа.
func AuthCookieForwardResponse(ctx context.Context, w http.ResponseWriter, _ proto.Message) error {
	md, ok := runtime.ServerMetadataFromContext(ctx)
	if !ok {
		return nil
	}

	vals := md.HeaderMD.Get(constant.AuthCookieMdKey)
	if len(vals) == 0 {
		return nil
	}

	w.Header().Del(textproto.CanonicalMIMEHeaderKey(runtime.MetadataHeaderPrefix + constant.AuthCookieMdKey))

	c := &http.Cookie{
		Name:     constant.AuthCookieName,
		Value:    vals[0],
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
	if c.Value == "" {
		c.MaxAge = -1
	} else {
		c.MaxAge = 30 * 24 * 3600
	}
	http.SetCookie(w, c)

	return nil
}
