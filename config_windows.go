package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type Config struct {
	ProtectedCode []byte `json:"protected_code,omitempty"`
	Manual        string `json:"manual_peers,omitempty"`
	Startup       bool   `json:"startup"`
	Paused        bool   `json:"paused"`
}

func configPath() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "ClipboardLink", "settings.json")
}
func loadConfig() (Config, string, error) {
	c := Config{Paused: true}
	b, e := os.ReadFile(configPath())
	if os.IsNotExist(e) {
		return c, "", nil
	}
	if e != nil {
		return c, "", e
	}
	if e = json.Unmarshal(b, &c); e != nil {
		return c, "", e
	}
	key, e := protect(c.ProtectedCode, true)
	if e != nil {
		return c, "", e
	}
	return c, string(key), nil
}
func saveConfig(c Config, code string) error {
	b, e := protect([]byte(code), false)
	if e != nil {
		return e
	}
	c.ProtectedCode = b
	data, e := json.MarshalIndent(c, "", "  ")
	if e != nil {
		return e
	}
	f := configPath()
	if e = os.MkdirAll(filepath.Dir(f), 0700); e != nil {
		return e
	}
	t, e := os.CreateTemp(filepath.Dir(f), "settings-")
	if e != nil {
		return e
	}
	name := t.Name()
	defer os.Remove(name)
	_, e = t.Write(data)
	ce := t.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(name, f)
}
