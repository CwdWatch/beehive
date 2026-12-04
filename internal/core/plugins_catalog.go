package core

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type PluginListing struct {
	Models []types.Model `json:"models"`
	Errors []string      `json:"errors"`
}
type listedPluginModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	ContextWindow uint64   `json:"contextWindow"`
	MaxTokens     uint64   `json:"maxTokens"`
	Reasoning     bool     `json:"reasoning"`
	Input         []string `json:"input"`
}
type pluginListingWire struct {
	Models []listedPluginModel `json:"models"`
	Errors []struct {
		Plugin  string `json:"plugin"`
		Message string `json:"message"`
	} `json:"errors"`
}

var projectPluginDirs []string
var projectPluginMu sync.Mutex
var pluginListingMu sync.Mutex
var pluginListingCache = map[string]pluginListingCacheEntry{}

type pluginListingCacheEntry struct {
	fingerprint string
	listing     *PluginListing
}

func RegisterProjectDir(cwd string) {
	d := filepath.Join(cwd, ".beehive", "plugins")
	projectPluginMu.Lock()
	defer projectPluginMu.Unlock()
	for _, x := range projectPluginDirs {
		if x == d {
			return
		}
	}
	projectPluginDirs = append(projectPluginDirs, d)
}
func PluginDirs(projectCwd *string) []string {
	dirs := []string{filepath.Join(os.Getenv("BEEHIVE_CODING_AGENT_DIR"), "plugins")}
	if os.Getenv("BEEHIVE_CODING_AGENT_DIR") == "" {
		dirs = []string{filepath.Join(os.Getenv("HOME"), ".beehive", "plugins")}
	}
	if projectCwd != nil {
		dirs = append(dirs, filepath.Join(*projectCwd, ".beehive", "plugins"))
	}
	return dirs
}
func pluginFingerprint(dirs []string) string {
	var entries []string
	for _, d := range dirs {
		fs, _ := filepath.Glob(filepath.Join(d, "*.py"))
		for _, f := range fs {
			if st, e := os.Stat(f); e == nil {
				entries = append(entries, fmt.Sprintf("%s:%d:%d", f, st.ModTime().UnixNano(), st.Size()))
			}
		}
	}
	sort.Strings(entries)
	return fmt.Sprint(entries)
}
func pluginPython() string {
	if p := os.Getenv("BEEHIVE_PLUGIN_PYTHON"); p != "" {
		return p
	}
	if p := os.Getenv("BEEHIVE_KERNEL_PYTHON"); p != "" {
		return p
	}
	return "python3"
}
func RouterModels() *PluginListing {
	dirs := PluginDirs(nil)
	projectPluginMu.Lock()
	dirs = append(dirs, projectPluginDirs...)
	projectPluginMu.Unlock()
	fp := pluginFingerprint(dirs)
	if fp == "[]" {
		return &PluginListing{}
	}
	key := fmt.Sprint(dirs)
	pluginListingMu.Lock()
	defer pluginListingMu.Unlock()
	if c, ok := pluginListingCache[key]; ok && c.fingerprint == fp {
		return c.listing
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := []string{"-m", "beehive_plugin.host", "list"}
	for _, d := range dirs {
		args = append(args, "--dir", d)
	}
	cmd := exec.CommandContext(ctx, pluginPython(), args...)
	out, e := cmd.Output()
	l := &PluginListing{}
	if e != nil {
		l.Errors = []string{fmt.Sprintf("plugins could not be listed: %v", e)}
	} else {
		var w pluginListingWire
		if e = json.Unmarshal(out, &w); e != nil {
			l.Errors = []string{fmt.Sprintf("unreadable plugin listing: %v", e)}
		} else {
			for _, x := range w.Models {
				m := types.Model{ID: x.ID, Name: x.Name, Api: "plugin-router", Provider: PluginProvider, Input: []types.ModelInput{}, ContextWindow: x.ContextWindow, MaxTokens: x.MaxTokens, MaxTokensExplicit: true}
				m.Cost = types.ModelCost{}
				for _, i := range x.Input {
					if i == "text" {
						m.Input = append(m.Input, types.ModelInputText)
					} else if i == "image" {
						m.Input = append(m.Input, types.ModelInputImage)
					}
				}
				m.Reasoning = x.Reasoning
				l.Models = append(l.Models, m)
			}
			for _, x := range w.Errors {
				l.Errors = append(l.Errors, "plugin "+x.Plugin+": "+x.Message)
			}
		}
	}
	pluginListingCache[key] = pluginListingCacheEntry{fp, l}
	return l
}
