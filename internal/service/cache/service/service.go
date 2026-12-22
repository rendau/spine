package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	dialTimeout   = 2 * time.Second
	socketTimeout = 2 * time.Second
	opTimeout     = 2 * time.Second
	maxRetries    = 1
)

type Service struct {
	client *redis.Client
}

func New(addr string, db int, password string) *Service {
	return &Service{
		client: redis.NewClient(&redis.Options{
			Addr:         addr,
			Password:     password,
			DB:           db,
			DialTimeout:  dialTimeout,
			ReadTimeout:  socketTimeout,
			WriteTimeout: socketTimeout,
			PoolTimeout:  socketTimeout,
			MaxRetries:   maxRetries,
		}),
	}
}

func (s *Service) Get(ctx context.Context, key string) ([]byte, bool, error) {
	opCtx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()

	data, err := s.client.Get(opCtx, key).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("redis get: %w", err)
	}
	return data, true, nil
}

func (s *Service) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	opCtx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()

	if err := s.client.Set(opCtx, key, value, ttl).Err(); err != nil {
		return fmt.Errorf("redis set: %w", err)
	}
	return nil
}

func (s *Service) Close() error {
	return s.client.Close()
}
