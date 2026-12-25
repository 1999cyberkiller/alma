package telegrambridge

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestFirstEmoji(t *testing.T) {
	for in, want := range map[string]string{
		"😂":   "😂",
		"❤️!": "❤️",
		"a🔥🔥": "🔥",
		"👩‍💻": "👩‍",
		"©":   "©",
		"ok":  "",
		"🇯🇵":  "🇯",
		"1️⃣": "",
		"👍🏽":  "👍",
		"❤":   "❤",
	} {
		if got := firstEmoji(in); got != want {
			t.Errorf("firstEmoji(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstGrapheme(t *testing.T) {
	for in, want := range map[string]string{
		"🎉":     "🎉",
		"❤️":    "❤️",
		"👍🏽x":   "👍🏽",
		"🇯🇵🇺":   "🇯🇵",
		"é!":    "é",
		"SKIP":  "S",
		"\r\nx": "\r\n",
	} {
		got, ok := firstGrapheme(in)
		if !ok || got != want {
			t.Errorf("firstGrapheme(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"👩‍💻", "\u1100\u1161", "क्ष", "\U00011000a"} {
		if _, ok := firstGrapheme(in); ok {
			t.Errorf("firstGrapheme(%q) should defer to Intl.Segmenter", in)
		}
	}
}

func TestJSParseInt(t *testing.T) {
	for in, want := range map[string]float64{" 7 ": 7, "0x7": 7, "8abc": 8, "-3": -3, "+4": 4, "0X1f": 31} {
		if got := jsParseInt(in); got != want {
			t.Errorf("parseInt(%q) = %v, want %v", in, got, want)
		}
	}
	for _, in := range []string{"", "x", "0x", "-", " - 1"} {
		if got := jsParseInt(in); !math.IsNaN(got) {
			t.Errorf("parseInt(%q) = %v, want NaN", in, got)
		}
	}
}

func TestGroupSettingNum(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got := groupSettingNum(-1, "reactionRate", 0.6); got != 0.6 {
		t.Fatalf("no file: %v", got)
	}
	dir := filepath.Join(home, ".config", "astra-app")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "group-settings.json"), []byte(`{"defaults":{"reactionRate":0.3,"randomBoostRate":"x"},"groups":{"-5":{"reactionRate":null},"-6":{"reactionRate":"0.9"}}}`), 0o644)
	if got := groupSettingNum(-1, "reactionRate", 0.6); got != 0.3 {
		t.Errorf("defaults: %v", got)
	}
	if got := groupSettingNum(-5, "reactionRate", 0.6); got != 0.6 {
		t.Errorf("null ?? default: %v", got)
	}
	if got := groupSettingNum(-6, "reactionRate", 0.6); got != 0.9 {
		t.Errorf("string coerces: %v", got)
	}
	if got := groupBoostRate(-1); got != 0 {
		t.Errorf("NaN boost: %v", got)
	}
}
