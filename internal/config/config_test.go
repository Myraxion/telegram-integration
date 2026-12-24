package config

import (
	"reflect"
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestFromEnv(t *testing.T) {
	cfg, err := FromEnv(env(map[string]string{
		"SERVER_ADDR":       "dns:localhost:5230/",
		"BOT_TOKEN":         " 123:token ",
		"BOT_PROXY_ADDR":    "http://telegram-proxy:8081",
		"ALLOWED_USERNAMES": " Alice, ,bob ,",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := &Config{
		ServerAddr:            "http://localhost:5230",
		BotToken:              "123:token",
		BotProxyAddr:          "http://telegram-proxy:8081",
		DataPath:              DefaultDataPath,
		AllowedUsernames:      []string{"alice", "bob"},
		ForwardOriginPosition: ForwardOriginTop,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("got %+v, want %+v", cfg, want)
	}
}

func TestFromEnvForkOptions(t *testing.T) {
	for _, tc := range []struct {
		name string
		pos  string
		tags string
		want Config
	}{
		{
			name: "defaults when unset",
			want: Config{ForwardOriginPosition: ForwardOriginTop},
		},
		{
			name: "bottom and mixed tags",
			pos:  " Bottom ",
			tags: " telegram, #inbox, ##notes, , #  ,work ",
			want: Config{
				ForwardOriginPosition: ForwardOriginBottom,
				DefaultTags:           []string{"#telegram", "#inbox", "#notes", "#work"},
			},
		},
		{
			name: "none position",
			pos:  "NONE",
			tags: "#only",
			want: Config{
				ForwardOriginPosition: ForwardOriginNone,
				DefaultTags:           []string{"#only"},
			},
		},
		{
			name: "explicit top",
			pos:  "top",
			tags: "  ,  ",
			want: Config{ForwardOriginPosition: ForwardOriginTop},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := FromEnv(env(map[string]string{
				"SERVER_ADDR":             "localhost:5230",
				"BOT_TOKEN":               "t",
				"FORWARD_ORIGIN_POSITION": tc.pos,
				"DEFAULT_TAGS":            tc.tags,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ForwardOriginPosition != tc.want.ForwardOriginPosition {
				t.Fatalf("ForwardOriginPosition = %q, want %q", cfg.ForwardOriginPosition, tc.want.ForwardOriginPosition)
			}
			if !reflect.DeepEqual(cfg.DefaultTags, tc.want.DefaultTags) {
				t.Fatalf("DefaultTags = %#v, want %#v", cfg.DefaultTags, tc.want.DefaultTags)
			}
		})
	}
}

func TestFromEnvRejectsInvalidSettings(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		values     map[string]string
	}{
		{"missing server", "SERVER_ADDR is required", map[string]string{"BOT_TOKEN": "t"}},
		{"blank server", "SERVER_ADDR is required", map[string]string{"SERVER_ADDR": " ", "BOT_TOKEN": "t"}},
		{"invalid server", "SERVER_ADDR must be an HTTP", map[string]string{"SERVER_ADDR": "ftp://memos", "BOT_TOKEN": "t"}},
		{"missing token", "BOT_TOKEN is required", map[string]string{"SERVER_ADDR": "localhost:5230"}},
		{"invalid forward origin position", "FORWARD_ORIGIN_POSITION must be one of top, bottom, none", map[string]string{"SERVER_ADDR": "localhost:5230", "BOT_TOKEN": "t", "FORWARD_ORIGIN_POSITION": "middle"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := FromEnv(env(tc.values)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestFromEnvKeepsDataPath(t *testing.T) {
	cfg, err := FromEnv(env(map[string]string{"SERVER_ADDR": "localhost", "BOT_TOKEN": "t", "DATA": "/data/data.txt"}))
	if err != nil || cfg.DataPath != "/data/data.txt" || cfg.AllowedUsernames != nil || cfg.DefaultTags != nil || cfg.ForwardOriginPosition != ForwardOriginTop {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}
