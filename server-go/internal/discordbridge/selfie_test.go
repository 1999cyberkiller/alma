package discordbridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/discord"
)

func TestSelfiePrompt(t *testing.T) {
	for text, want := range map[string]string{
		"[From: 裸体] nsfw selfie": selfieDefault, // the [From:] tag is not read
		"[msg:1] 来张全裸 nsfw 自拍":   selfieKeywords[0].prompt,
		"nsfw 自拍 裸":              selfieKeywords[1].prompt,
		"nsfw 自拍 内衣 性感":          selfieKeywords[2].prompt,
		"nsfw 自拍 性感":             selfieKeywords[3].prompt,
		"selfie NSFW please":     selfieDefault,
	} {
		if got := selfiePrompt(text); got != want {
			t.Errorf("selfiePrompt(%q) = %q, want %q", text, got, want)
		}
	}
}

// The owner's DM: the first path line `alma selfie local` prints, if the
// file is there; a failed run or a missing file leaves the turn to run.
func TestSelfiePath(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "selfie.png")
	os.WriteFile(img, []byte("png"), 0o644)
	args := filepath.Join(dir, "args")
	bin := filepath.Join(dir, "alma")
	os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" > "+args+"\necho generating\necho \"  "+img+"  \"\necho /other.png\n"), 0o755)
	if got := selfiePath(context.Background(), bin, "a prompt"); got != img {
		t.Fatalf("selfiePath = %q", got)
	}
	if a, _ := os.ReadFile(args); strings.TrimSpace(string(a)) != "selfie local a prompt" {
		t.Errorf("args %q", a)
	}
	os.Remove(img)
	if got := selfiePath(context.Background(), bin, "a prompt"); got != "" {
		t.Errorf("a missing file: %q", got)
	}
	fail := filepath.Join(dir, "fail")
	os.WriteFile(fail, []byte("#!/bin/sh\necho "+img+"\nexit 1\n"), 0o755)
	os.WriteFile(img, []byte("png"), 0o644)
	if got := selfiePath(context.Background(), fail, "p"); got != "" {
		t.Errorf("a failed run: %q", got)
	}
}

func TestSelfieOwner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if isOwner("901") {
		t.Error("an owner with no USER.md")
	}
	os.MkdirAll(filepath.Join(home, ".config", "astra-app"), 0o755)
	os.WriteFile(filepath.Join(home, ".config", "astra-app", "USER.md"), []byte("---\nname: Owner\ndiscord_id: \"901\"\n---\n"), 0o644)
	if !isOwner("901") || isOwner("902") || isOwner("") {
		t.Error("isOwner")
	}
}

// inbound's split with Go's own bot: the owner's DM asking for a selfie
// runs `alma selfie local` and sends the photo (handled); someone else, a
// guild message, a DM with no keyword or a failed run are left to the
// turn (not handled) — none of it calls Node. ALMA_NODE_DC_SELFIE=1 sends
// the selfie ask to Node's 'inbound' op again.
func TestSelfieInbound(t *testing.T) {
	for _, e := range []string{EnvNodeLog, EnvNodeSelfie, "ALMA_NODE_CHANNEL_DISCORD", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY", "ALMA_NODE_DISCORD"} {
		t.Setenv(e, "")
	}
	f := &fakeRT{}
	b := newTestBot(t, f, Config{})
	rt := discord.New(discord.Config{Logf: t.Logf})
	t.Cleanup(rt.Close)
	b.own = rt.NewOwned("t", discord.OwnHooks{})
	home, _ := os.UserHomeDir()
	os.MkdirAll(filepath.Join(home, ".config", "astra-app"), 0o755)
	os.WriteFile(filepath.Join(home, ".config", "astra-app", "USER.md"), []byte("---\nname: Owner\ndiscord_id: \"901\"\n---\n"), 0o644)

	dir := t.TempDir()
	img := filepath.Join(dir, "selfie.png")
	os.WriteFile(img, []byte("png"), 0o644)
	runs := filepath.Join(dir, "runs")
	ok := filepath.Join(dir, "alma")
	os.WriteFile(ok, []byte("#!/bin/sh\necho \"$*\" >> "+runs+"\necho "+img+"\n"), 0o755)
	bad := filepath.Join(dir, "alma-bad")
	os.WriteFile(bad, []byte("#!/bin/sh\necho \"$*\" >> "+runs+"\nexit 1\n"), 0o755)
	b.s.cfg.SelfieBin = ok

	old := selfieSend
	t.Cleanup(func() { selfieSend = old })
	var sent []string
	selfieSend = func(_ *Bot, ch, p string) { sent = append(sent, ch+" "+p) }
	nRuns := func() int {
		r, _ := os.ReadFile(runs)
		return strings.Count(string(r), "selfie local")
	}

	ask := inboundMessage{channelID: "dm1", userID: "901", text: "[msg:7] 来张 nsfw 内衣自拍"}
	cases := []struct {
		name    string
		m       inboundMessage
		handled bool
		runs    int
	}{
		{"someone else", inboundMessage{channelID: "dm2", userID: "902", text: ask.text}, false, 0},
		{"guild", inboundMessage{channelID: "700", userID: "901", text: ask.text, isGuild: true}, false, 0},
		{"no keyword", inboundMessage{channelID: "dm1", userID: "901", text: "send me a selfie"}, false, 0},
		{"owner's ask", ask, true, 1},
	}
	for _, c := range cases {
		before := nRuns()
		h, err := b.inbound(c.m)
		if err != nil || h != c.handled || nRuns()-before != c.runs {
			t.Errorf("%s: handled %v err %v runs %d", c.name, h, err, nRuns()-before)
		}
	}
	if len(sent) != 1 || sent[0] != "dm1 "+img {
		t.Errorf("photo sends %v", sent)
	}
	if r, _ := os.ReadFile(runs); !strings.Contains(string(r), "selfie local "+selfieKeywords[2].prompt) {
		t.Errorf("selfie args %q", r)
	}

	b.s.cfg.SelfieBin = bad
	if h, err := b.inbound(ask); h || err != nil {
		t.Errorf("a failed run: handled %v err %v", h, err)
	}
	if len(sent) != 1 {
		t.Errorf("a failed run sent %v", sent)
	}
	if c := f.take(); len(c) != 0 {
		t.Errorf("calls to Node: %v", c)
	}

	t.Setenv(EnvNodeSelfie, "1")
	b.s.cfg.SelfieBin = ok
	before := nRuns()
	if _, err := b.inbound(ask); err != nil {
		t.Fatal(err)
	}
	if c := f.take(); len(c) != 1 || c[0] != "inbound" || nRuns() != before {
		t.Errorf("ALMA_NODE_DC_SELFIE=1: calls %v, runs %d", c, nRuns()-before)
	}
	if h, _ := b.inbound(inboundMessage{channelID: "dm1", userID: "901", text: "hello"}); h {
		t.Error("a plain DM handled")
	}
	if c := f.take(); len(c) != 0 {
		t.Errorf("a plain DM called Node: %v", c)
	}
}
