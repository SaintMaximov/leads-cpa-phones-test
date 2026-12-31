package advertiser

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/SaintMaximov/leads-cpa-phones-test/internal/domain"
	"go.yaml.in/yaml/v3"
)

type config struct {
	Default     *rules           `yaml:"default"`
	Advertisers []advertiserRule `yaml:"advertisers"`
}

type advertiserRule struct {
	ID    *int64 `yaml:"id"`
	Rules rules  `yaml:",inline"`
}

type rules struct {
	Delay             *time.Duration `yaml:"delay"`
	DuplicateSuffixes []yaml.Node    `yaml:"duplicate_suffixes"`
	UnknownSuffixes   []yaml.Node    `yaml:"unknown_suffixes"`
	Error             *string        `yaml:"error"`
}

type profile struct {
	delay    time.Duration
	err      error
	suffixes [10]domain.Membership
}

// Load reads and validates the simulator profiles once, before serving checks.
func Load(path string) (*Client, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open advertiser configuration: %w", err)
	}
	defer func() { _ = file.Close() }()
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	var cfg config
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode advertiser configuration: %w", err)
	}
	if cfg.Default == nil {
		return nil, errors.New("advertiser configuration requires default rules")
	}
	fallback, err := cfg.Default.compile()
	if err != nil {
		return nil, fmt.Errorf("default advertiser rules: %w", err)
	}
	client := &Client{fallback: fallback, advertisers: make(map[int64]profile, len(cfg.Advertisers))}
	for _, override := range cfg.Advertisers {
		if override.ID == nil {
			return nil, errors.New("advertiser override requires an id")
		}
		id := *override.ID
		if _, exists := client.advertisers[id]; exists {
			return nil, fmt.Errorf("duplicate advertiser id %d", id)
		}
		p, err := override.Rules.inherit(*cfg.Default).compile()
		if err != nil {
			return nil, fmt.Errorf("advertiser %d rules: %w", id, err)
		}
		client.advertisers[id] = p
	}
	return client, nil
}

func (r rules) inherit(defaults rules) rules {
	if r.Delay == nil {
		r.Delay = defaults.Delay
	}
	if r.DuplicateSuffixes == nil {
		r.DuplicateSuffixes = defaults.DuplicateSuffixes
	}
	if r.UnknownSuffixes == nil {
		r.UnknownSuffixes = defaults.UnknownSuffixes
	}
	if r.Error == nil {
		r.Error = defaults.Error
	}
	return r
}

func (r rules) compile() (profile, error) {
	var p profile
	if r.Delay != nil {
		p.delay = *r.Delay
		if p.delay < 0 {
			return profile{}, errors.New("delay must not be negative")
		}
	}
	if r.Error != nil {
		switch *r.Error {
		case "":
		case "rate_limited":
			p.err = domain.ErrRateLimited
		case "unavailable":
			p.err = errors.New("advertiser unavailable")
		default:
			return profile{}, errors.New("error must be rate_limited or unavailable")
		}
	}
	for i := range p.suffixes {
		p.suffixes[i] = domain.MembershipAbsent
	}
	if err := p.setSuffixes(r.DuplicateSuffixes, domain.MembershipPresent); err != nil {
		return profile{}, fmt.Errorf("duplicate_suffixes: %w", err)
	}
	if err := p.setSuffixes(r.UnknownSuffixes, domain.MembershipUnknown); err != nil {
		return profile{}, fmt.Errorf("unknown_suffixes: %w", err)
	}
	return p, nil
}

func (p *profile) setSuffixes(nodes []yaml.Node, membership domain.Membership) error {
	for i := range nodes {
		node := &nodes[i]
		var digit int
		// Decoding into int alone would silently truncate floating-point values.
		if node.ShortTag() != "!!int" || node.Decode(&digit) != nil || digit < 0 || digit >= len(p.suffixes) {
			return errors.New("suffix must be an integer from 0 to 9")
		}
		if previous := p.suffixes[digit]; previous != domain.MembershipAbsent && previous != membership {
			return fmt.Errorf("suffix %d appears in both lists", digit)
		}
		p.suffixes[digit] = membership
	}
	return nil
}
