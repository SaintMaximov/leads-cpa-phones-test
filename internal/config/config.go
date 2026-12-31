package config

import (
	"errors"
	"log/slog"
	"time"

	"github.com/caarlos0/env/v11"
)

const DBTimeout = 3 * time.Second

type Config struct {
	Address             string        `env:"HTTP_ADDR" envDefault:":8080"`
	DatabaseURL         string        `env:"DATABASE_URL,notEmpty" envDefault:"postgres://phones:phones@localhost:5432/phones?sslmode=disable"`
	MockFile            string        `env:"ADVERTISER_MOCK_CONFIG" envDefault:"config/advertiser_mock.yaml"`
	PoolSize            int32         `env:"DB_MAX_CONNS" envDefault:"20"`
	APIConcurrency      int           `env:"API_CONCURRENCY" envDefault:"10"`
	WorkerDBConcurrency int           `env:"WORKER_DB_CONCURRENCY" envDefault:"8"`
	Workers             int           `env:"MAX_WORKERS" envDefault:"100"`
	PerAdvertiser       int           `env:"MAX_PER_ADVERTISER" envDefault:"10"`
	QuotaWait           time.Duration `env:"QUOTA_WAIT_TIMEOUT" envDefault:"10s"`
	AdvertiserTimeout   time.Duration `env:"ADVERTISER_TIMEOUT" envDefault:"2s"`
	Grace               time.Duration `env:"FINALIZATION_GRACE_PERIOD" envDefault:"1s"`
	Retention           time.Duration `env:"RESULT_TTL" envDefault:"12h"`
	ShutdownTimeout     time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"15s"`
	LogLevel            slog.Level    `env:"LOG_LEVEL" envDefault:"INFO"`
}

func Load() (Config, error) {
	c, err := env.ParseAs[Config]()
	if err != nil {
		return Config{}, errors.New("invalid environment configuration")
	}
	if c.APIConcurrency < 1 || c.WorkerDBConcurrency < 1 || c.Workers < 1 || c.PerAdvertiser < 1 {
		return Config{}, errors.New("concurrency limits must be positive")
	}
	if c.PerAdvertiser >= c.Workers {
		return Config{}, errors.New("MAX_PER_ADVERTISER must be less than MAX_WORKERS to leave capacity for other advertisers")
	}
	if c.APIConcurrency > int(c.PoolSize)-c.WorkerDBConcurrency-2 || c.PoolSize < 4 {
		return Config{}, errors.New("DB_MAX_CONNS must cover API and worker concurrency plus two background connections")
	}
	if c.QuotaWait < time.Microsecond || c.AdvertiserTimeout <= 0 || c.Grace < 0 || c.Retention <= 0 || c.ShutdownTimeout <= 0 || c.AdvertiserTimeout+DBTimeout+c.Grace <= 0 {
		return Config{}, errors.New("invalid duration configuration")
	}
	return c, nil
}
