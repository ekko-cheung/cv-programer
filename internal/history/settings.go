package history

import (
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strings"
	"unicode"
)

const AppID = "com.cvprogramer.app"

var SyncCategories = [...]string{"text", "code", "link", "image"}

type S3Config struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	AccessKey string `json:"access_key"`
	PathStyle bool   `json:"path_style"`
}

type SyncConfig struct {
	Enabled      bool     `json:"enabled"`
	Categories   []string `json:"categories"`
	IntervalSecs int      `json:"interval_secs"`
	MaxBlobMB    int      `json:"max_blob_mb"`
}

type Appearance struct {
	Glass        bool   `json:"glass"`
	GlassOpacity int    `json:"glass_opacity"`
	FontUI       string `json:"font_ui"`
	FontMono     string `json:"font_mono"`
}

type Settings struct {
	DisableAutoUpdateCheck bool       `json:"disable_auto_update_check,omitempty"`
	Hotkey                 string     `json:"hotkey"`
	MaxItems               int        `json:"max_items"`
	S3                     S3Config   `json:"s3"`
	Sync                   SyncConfig `json:"sync"`
	Appearance             Appearance `json:"appearance"`
}

func DefaultHotkey() string {
	if runtime.GOOS == "darwin" {
		return "Super+Shift+V"
	}
	return "Control+Shift+V"
}

func DefaultSettings() Settings {
	return Settings{
		Hotkey: DefaultHotkey(), MaxItems: 2000,
		Sync:       SyncConfig{IntervalSecs: 300, MaxBlobMB: 10},
		Appearance: Appearance{GlassOpacity: 70},
	}
}

func (s Settings) Sanitized() Settings {
	s.MaxItems = max(50, min(20000, s.MaxItems))
	s.Sync.IntervalSecs = max(60, min(3600, s.Sync.IntervalSecs))
	s.Sync.MaxBlobMB = max(1, min(100, s.Sync.MaxBlobMB))
	s.Appearance.GlassOpacity = max(30, min(95, s.Appearance.GlassOpacity))
	s.Appearance.FontUI = cleanFont(s.Appearance.FontUI)
	s.Appearance.FontMono = cleanFont(s.Appearance.FontMono)
	categories := make([]string, 0, len(SyncCategories))
	for _, category := range SyncCategories {
		if slices.Contains(s.Sync.Categories, category) {
			categories = append(categories, category)
		}
	}
	s.Sync.Categories = categories
	return s
}

func cleanFont(value string) string {
	out := make([]rune, 0, 200)
	for _, char := range value {
		if unicode.IsLetter(char) || unicode.IsNumber(char) || strings.ContainsRune(" ,'\"-_ .", char) {
			out = append(out, char)
			if len(out) == cap(out) {
				break
			}
		}
	}
	return strings.TrimSpace(string(out))
}

func (s *Store) Settings() (Settings, error) {
	value := DefaultSettings()
	var data string
	err := s.db.QueryRow("SELECT value FROM kv WHERE key='settings'").Scan(&data)
	if err != nil {
		if errors.Is(err, errNoRows) {
			return value.Sanitized(), nil
		}
		return Settings{}, err
	}
	if json.Unmarshal([]byte(data), &value) != nil {
		value = DefaultSettings()
	}
	return value.Sanitized(), nil
}

func (s *Store) SaveSettings(value Settings) error {
	data, err := json.Marshal(value.Sanitized())
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO kv(key,value) VALUES('settings',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", data)
	return err
}
