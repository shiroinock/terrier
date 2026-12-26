// Package xsync logs in to X and brings the bookmarks into the library: login, sync, status, logout.
// The network calls are made by xapi, the tokens are kept by xtoken, the posts become items through
// xpost and ingest. This package decides what to read, how much, and when to stop.
package xsync

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config is config/x.yaml of the library.
type Config struct {
	Enabled         *bool  `yaml:"enabled"`
	Collection      string `yaml:"collection"`       // id or title; made when there is none
	DailyBudget     int    `yaml:"daily_budget"`     // resources per UTC day (150 to 10000)
	IncrementalPage int    `yaml:"incremental_page"` // posts of one page when looking for new bookmarks (1 to 100)
	BackfillPage    int    `yaml:"backfill_page"`    // posts of one page when reading the old ones (1 to 100)
	Media           string `yaml:"media"`            // link: the pictures stay at their address
	RescanBudget    int    `yaml:"rescan_budget"`    // resources per UTC day that the monthly rescan may read (150 to 10000)
}

// Defaults of config/x.yaml.
const (
	DefaultCollection      = "X ブックマーク"
	DefaultDailyBudget     = 300
	DefaultIncrementalPage = 20
	DefaultBackfillPage    = 100
	DefaultRescanBudget    = 1000
)

// On says whether the sync is switched on (it is, unless the file says enabled: false).
func (c Config) On() bool { return c.Enabled == nil || *c.Enabled }

// LoadConfig reads config/x.yaml; a missing file gives the defaults.
func LoadConfig(root string) (Config, []string, error) {
	var c Config
	var warn []string
	p := filepath.Join(root, "config", "x.yaml")
	if b, err := os.ReadFile(p); err == nil {
		if err := yaml.Unmarshal(b, &c); err != nil {
			return c, nil, fmt.Errorf("config/x.yaml が読めない: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return c, nil, fmt.Errorf("config/x.yaml が読めない: %w", err)
	}
	if c.Collection == "" {
		c.Collection = DefaultCollection
	}
	if c.DailyBudget == 0 {
		c.DailyBudget = DefaultDailyBudget
	}
	if c.IncrementalPage == 0 {
		c.IncrementalPage = DefaultIncrementalPage
	}
	if c.BackfillPage == 0 {
		c.BackfillPage = DefaultBackfillPage
	}
	if c.RescanBudget == 0 {
		c.RescanBudget = DefaultRescanBudget
	}
	if !c.On() { // a switched-off sync is not held to its numbers: status still works
		return c, warn, nil
	}
	if c.DailyBudget < 150 || c.DailyBudget > 10000 {
		return c, nil, fmt.Errorf("config/x.yaml の daily_budget は 150〜10000: %d", c.DailyBudget)
	}
	if c.RescanBudget < 150 || c.RescanBudget > 10000 {
		return c, nil, fmt.Errorf("config/x.yaml の rescan_budget は 150〜10000: %d", c.RescanBudget)
	}
	for name, n := range map[string]int{"incremental_page": c.IncrementalPage, "backfill_page": c.BackfillPage} {
		if n < 1 || n > 100 {
			return c, nil, fmt.Errorf("config/x.yaml の %s は 1〜100: %d", name, n)
		}
	}
	if c.Media != "" && c.Media != "link" {
		warn = append(warn, fmt.Sprintf("config/x.yaml の media: %s はまだ使えない。link として扱う", c.Media))
	}
	return c, warn, nil
}
