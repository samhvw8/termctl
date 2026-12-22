package tui

import (
	"fmt"
	"strings"
	"testing"
)

type fakeConfigProvider struct {
	path   string
	values map[string]string
	reject map[string]string
}

func newFakeConfigProvider() *fakeConfigProvider {
	return &fakeConfigProvider{
		path:   "/tmp/fake-config",
		values: map[string]string{},
		reject: map[string]string{"bad": "invalid value 'bad'"},
	}
}

func (f *fakeConfigProvider) Path() string { return f.path }

func (f *fakeConfigProvider) Load() ([]ConfigScope, error) {
	bw := "auto"
	bwSrc := "default"
	if v, ok := f.values["batch-window"]; ok {
		bw, bwSrc = v, f.path
	}
	agyMQ, agyMQSrc := "off", "default: profile"
	if v, ok := f.values["harness.agy.msg-queue"]; ok {
		agyMQ, agyMQSrc = v, f.path
	}
	agyDWB, agyDWBSrc := "on", "default: profile"
	if v, ok := f.values["harness.agy.deliver-when-busy"]; ok {
		agyDWB, agyDWBSrc = v, f.path
	}
	agyBW, agyBWSrc := "inherit", "default: profile"
	if v, ok := f.values["harness.agy.batch-window"]; ok {
		agyBW, agyBWSrc = v, f.path
	}
	clMQ, clMQSrc := "on", "default: profile"
	if v, ok := f.values["harness.claude.msg-queue"]; ok {
		clMQ, clMQSrc = v, f.path
	}
	return []ConfigScope{
		{
			Name: "global", Title: "global defaults", Customized: len(f.values) > 0 && f.values["batch-window"] != "",
			Items: []ConfigItem{
				{
					FullKey: "batch-window", ShortKey: "batch-window", Value: bw, Default: "auto", Source: bwSrc,
					ValuesHint: "auto | off | 0s..60s", About: "global batch window",
					Options: []string{"auto", "off", "2s", "5s"}, AllowCustom: true, EnvVar: "TERMCTL_BATCH_WINDOW",
				},
			},
		},
		{
			Name: "agy", Title: "harness.agy", Customized: true,
			Items: []ConfigItem{
				{
					FullKey: "harness.agy.msg-queue", ShortKey: "msg-queue", Value: agyMQ, Default: "off", Source: agyMQSrc,
					ValuesHint: "on | off", About: "auto-queue msg/send", Options: []string{"on", "off"}, EnvVar: "TERMCTL_HARNESS_AGY_MSG_QUEUE",
				},
				{
					FullKey: "harness.agy.deliver-when-busy", ShortKey: "deliver-when-busy", Value: agyDWB, Default: "on", Source: agyDWBSrc,
					ValuesHint: "on | off", About: "deliver while working", Options: []string{"on", "off"}, EnvVar: "TERMCTL_HARNESS_AGY_DELIVER_WHEN_BUSY",
				},
				{
					FullKey: "harness.agy.batch-window", ShortKey: "batch-window", Value: agyBW, Default: "inherit", Source: agyBWSrc,
					ValuesHint: "inherit | auto | off | 0s..60s", About: "per-harness batch window",
					Options: []string{"inherit", "auto", "off", "2s"}, AllowCustom: true, EnvVar: "TERMCTL_HARNESS_AGY_BATCH_WINDOW",
				},
			},
		},
		{
			Name: "claude", Title: "harness.claude", Customized: f.values["harness.claude.msg-queue"] != "",
			Items: []ConfigItem{
				{
					FullKey: "harness.claude.msg-queue", ShortKey: "msg-queue", Value: clMQ, Default: "on", Source: clMQSrc,
					ValuesHint: "on | off", About: "auto-queue msg/send", Options: []string{"on", "off"}, EnvVar: "TERMCTL_HARNESS_CLAUDE_MSG_QUEUE",
				},
			},
		},
	}, nil
}

func (f *fakeConfigProvider) Set(fullKey, value string) (string, error) {
	if msg, bad := f.reject[value]; bad {
		return "", fmt.Errorf("%s", msg)
	}
	f.values[fullKey] = value
	return "", nil
}

func (f *fakeConfigProvider) Unset(fullKey string) error {
	delete(f.values, fullKey)
	return nil
}

func TestConfigModelNavigationFilterCycleEditAndUnset(t *testing.T) {
	p := newFakeConfigProvider()
	m, err := NewConfigModel(p, "agy")
	if err != nil {
		t.Fatal(err)
	}
	if m.currentScope() == nil || m.currentScope().Name != "agy" || m.Focus != focusSettings {
		t.Fatalf("initialScope agy failed: scope=%v focus=%v", m.currentScope(), m.Focus)
	}

	// Space cycles agy msg-queue off -> on and saves immediately.
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: ' '})
	if p.values["harness.agy.msg-queue"] != "on" || !strings.Contains(m.Status, "Saved harness.agy.msg-queue = on") {
		t.Fatalf("cycle failed: vals=%v status=%q", p.values, m.Status)
	}

	// 'u' unsets and restores profile default "off".
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: 'u'})
	if _, exists := p.values["harness.agy.msg-queue"]; exists || !strings.Contains(m.Status, "Reset harness.agy.msg-queue -> off") {
		t.Fatalf("unset failed: vals=%v status=%q", p.values, m.Status)
	}

	// Move down to batch-window (index 2), open inline edit with Enter, test validation error then valid save.
	m.HandleKey(KeyEvent{Kind: KeyDown})
	m.HandleKey(KeyEvent{Kind: KeyDown})
	if m.currentItem().ShortKey != "batch-window" {
		t.Fatalf("expected batch-window, got %s", m.currentItem().ShortKey)
	}
	m.HandleKey(KeyEvent{Kind: KeyEnter})
	if m.Prompt != cfgPromptEdit {
		t.Fatalf("expected edit prompt, got %v", m.Prompt)
	}
	// Clear prefilled "inherit" and type "bad".
	for range []rune(m.PromptBuf) {
		m.HandleKey(KeyEvent{Kind: KeyBackspace})
	}
	for _, r := range "bad" {
		m.HandleKey(KeyEvent{Kind: KeyRune, Rune: r})
	}
	m.HandleKey(KeyEvent{Kind: KeyEnter})
	if !m.StatusErr || !strings.Contains(m.Status, "invalid value") {
		t.Fatalf("expected validation error, got err=%v status=%q", m.StatusErr, m.Status)
	}

	// Save valid custom value "7s".
	m.HandleKey(KeyEvent{Kind: KeyEnter})
	for range []rune(m.PromptBuf) {
		m.HandleKey(KeyEvent{Kind: KeyBackspace})
	}
	for _, r := range "7s" {
		m.HandleKey(KeyEvent{Kind: KeyRune, Rune: r})
	}
	m.HandleKey(KeyEvent{Kind: KeyEnter})
	if p.values["harness.agy.batch-window"] != "7s" || m.StatusErr {
		t.Fatalf("custom save failed: vals=%v status=%q", p.values, m.Status)
	}

	// Filter scopes with '/'.
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: '/'})
	for _, r := range "clau" {
		m.HandleKey(KeyEvent{Kind: KeyRune, Rune: r})
	}
	m.HandleKey(KeyEvent{Kind: KeyEnter})
	if len(m.Scopes) != 1 || m.Scopes[0].Name != "claude" {
		t.Fatalf("filter failed: scopes=%+v", m.Scopes)
	}

	// Render wide and narrow frames cleanly.
	wide := RenderConfig(m, 100, 24)
	if !strings.Contains(wide, "msg-queue") || !strings.Contains(wide, "claude") {
		t.Fatalf("wide render missing content:\n%s", wide)
	}
	narrow := RenderConfig(m, 44, 20)
	if !strings.Contains(narrow, "msg-queue") || !strings.Contains(narrow, "SCOPES") {
		t.Fatalf("narrow render missing content:\n%s", narrow)
	}

	// Quit with 'q'.
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: 'q'})
	if !m.Quit {
		t.Fatal("expected Quit=true after 'q'")
	}
}
