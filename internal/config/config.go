package config

import (
	"errors"
	"log/slog"
	"time"

	"github.com/caarlos0/env/v11"
)

const DBTimeout = 3 * time.Second

type Config struct {
	Address             string        `env:"HTTP_ADDR" envDefault:"127.0.0.1:8080"`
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
	if err := c.validateConcurrency(); err != nil {
		return Config{}, err
	}
	if err := c.validateTimeouts(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c Config) validateConcurrency() error {
	if c.Workers < 1 {
		return errors.New("MAX_WORKERS must be positive")
	}
	if c.PerAdvertiser < 1 || c.PerAdvertiser >= c.Workers {
		return errors.New("MAX_PER_ADVERTISER must be positive and less than MAX_WORKERS")
	}
	if c.APIConcurrency < 1 || c.WorkerDBConcurrency < 1 {
		return errors.New("API_CONCURRENCY and WORKER_DB_CONCURRENCY must be positive")
	}
	if c.PoolSize < 4 {
		return errors.New("DB_MAX_CONNS must be at least 4")
	}
	// Dispatcher and maintenance each need a connection even at full load.
	if c.APIConcurrency > int(c.PoolSize)-c.WorkerDBConcurrency-2 {
		return errors.New("DB_MAX_CONNS must cover API and worker concurrency plus two background connections")
	}
	return nil
}

func (c Config) validateTimeouts() error {
	if c.QuotaWait < time.Microsecond {
		return errors.New("QUOTA_WAIT_TIMEOUT must be at least one microsecond")
	}
	if c.AdvertiserTimeout <= 0 {
		return errors.New("ADVERTISER_TIMEOUT must be positive")
	}
	if c.Grace < 0 {
		return errors.New("FINALIZATION_GRACE_PERIOD must not be negative")
	}
	if c.AdvertiserTimeout+DBTimeout+c.Grace <= 0 {
		return errors.New("combined reservation recovery delay overflows time.Duration")
	}
	if c.Retention <= 0 {
		return errors.New("RESULT_TTL must be positive")
	}
	if c.ShutdownTimeout <= 0 {
		return errors.New("SHUTDOWN_TIMEOUT must be positive")
	}
	return nil
}
