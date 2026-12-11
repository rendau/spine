package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rendau/spine/internal/domain/session/model"
)

const TokenTTL = 30 * 24 * time.Hour

type ctxKey struct{}

type tokenClaims struct {
	PwdVer string `json:"pv"`
	jwt.RegisteredClaims
}

type Service struct {
	secret []byte
}

func New(jwtSecret string) *Service {
	return &Service{secret: []byte(jwtSecret)}
}

func (s *Service) CreateToken(usrId int64, pwdVersion string) (string, error) {
	if len(s.secret) == 0 {
		return "", errors.New("jwt secret is empty")
	}
	now := time.Now()
	claims := tokenClaims{
		PwdVer: pwdVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.FormatInt(usrId, 10),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(TokenTTL)),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(s.secret)
	if err != nil {
		return "", fmt.Errorf("jwt.SignedString: %w", err)
	}
	return signed, nil
}

func (s *Service) ParseToken(rawToken string) (int64, string, error) {
	if rawToken == "" || len(s.secret) == 0 {
		return 0, "", errors.New("empty token or secret")
	}
	var claims tokenClaims
	parsed, err := jwt.ParseWithClaims(rawToken, &claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return s.secret, nil
	})
	if err != nil || !parsed.Valid {
		return 0, "", fmt.Errorf("invalid jwt: %w", err)
	}
	usrId, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil || usrId <= 0 {
		return 0, "", errors.New("invalid subject in jwt")
	}
	return usrId, claims.PwdVer, nil
}

func (s *Service) WithContext(ctx context.Context, sess *model.Session) context.Context {
	if sess == nil {
		sess = &model.Session{}
	}
	return context.WithValue(ctx, ctxKey{}, sess)
}

func (s *Service) FromContext(ctx context.Context) *model.Session {
	if ctx == nil {
		return &model.Session{}
	}
	if sess, ok := ctx.Value(ctxKey{}).(*model.Session); ok && sess != nil {
		return sess
	}
	return &model.Session{}
}

func (s *Service) CtxIsAuthed(ctx context.Context) bool {
	return s.FromContext(ctx).IsAuthed()
}

func (s *Service) CtxIsAdmin(ctx context.Context) bool {
	return s.FromContext(ctx).Admin()
}

func (s *Service) CtxGetId(ctx context.Context) int64 {
	return s.FromContext(ctx).Id
}
