package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Entry is one target's build record in the cache.
type Entry struct {
	RecipeHash string            `json:"recipe_hash"`
	Inputs     map[string]string `json:"inputs"`
	Outputs    map[string]string `json:"outputs"`
	Prereqs    []string          `json:"prereqs"`
	DurationMS int64             `json:"duration_ms"`
	BuiltAt    string            `json:"built_at"`
}

// Cache is the on-disk hash cache (.sanad/cache.json).
type Cache struct {
	Version int               `json:"version"`
	Tool    string            `json:"tool"`
	Targets map[string]*Entry `json:"targets"`

	path  string
	dirty bool
}

func cachePath(root string) string { return filepath.Join(root, ".sanad", "cache.json") }

func LoadCache(root string) *Cache {
	c := &Cache{Version: 1, Tool: "sanad", Targets: map[string]*Entry{}, path: cachePath(root)}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return c
	}
	if err := json.Unmarshal(data, c); err != nil {
		c.Targets = map[string]*Entry{}
		return c
	}
	if c.Targets == nil {
		c.Targets = map[string]*Entry{}
	}
	return c
}

func (c *Cache) Get(name string) *Entry { return c.Targets[name] }

func (c *Cache) Put(name string, e *Entry) {
	c.Targets[name] = e
	c.dirty = true
}

func (c *Cache) Delete(name string) {
	if _, ok := c.Targets[name]; ok {
		delete(c.Targets, name)
		c.dirty = true
	}
}

func (c *Cache) Save() error {
	if !c.dirty {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return err
	}
	c.dirty = false
	return nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFileOrEmpty(path string) string {
	h, err := hashFile(path)
	if err != nil {
		return ""
	}
	return h
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// cacheStats summarises a cache for `sanad cache`.
type cacheStats struct {
	Targets int
	Cached  int
	Entries int
	Bytes   int64
	Oldest  time.Time
	Newest  time.Time
}

func (c *Cache) Stats() cacheStats {
	st := cacheStats{Entries: len(c.Targets)}
	if fi, err := os.Stat(c.path); err == nil {
		st.Bytes = fi.Size()
	}
	names := make([]string, 0, len(c.Targets))
	for k := range c.Targets {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		e := c.Targets[k]
		if e == nil || e.BuiltAt == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, e.BuiltAt); err == nil {
			if st.Oldest.IsZero() || t.Before(st.Oldest) {
				st.Oldest = t
			}
			if t.After(st.Newest) {
				st.Newest = t
			}
		}
	}
	return st
}

func (c *Cache) Prune(missing func(name string) bool) int {
	n := 0
	for k := range c.Targets {
		if missing(k) {
			delete(c.Targets, k)
			c.dirty = true
			n++
		}
	}
	return n
}

func joinPrereqs(list []string) string { return strings.Join(list, " ") }
