package discordbridge

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G21c: inboundShortcut's NSFW selfie for the owner's DM with Go's own bot:
// `alma selfie local <prompt>` (the prompt picked by the DM's keywords) and
// the first path line it prints sent as a photo. ALMA_NODE_DC_SELFIE=1
// hands it to Node (through its proxy bot) again.
const EnvNodeSelfie = "ALMA_NODE_DC_SELFIE"

const (
	selfieBinary  = "/usr/local/bin/astra-app"
	selfieWait    = 180 * time.Second
	selfieDefault = "woman in black lace lingerie, sensual pose, soft warm bedroom lighting, candid photo, real skin texture, shot on iphone"
)

// selfieKeywords is inboundShortcut's nsfwPrompts, in its order.
var selfieKeywords = []struct{ keyword, prompt string }{
	{"全裸", "nude woman lying on bed, soft warm lighting, candid intimate photo, real skin texture, natural pose"},
	{"裸", "nude woman in bedroom, soft lighting, intimate selfie, natural body, real skin texture"},
	{"内衣", "woman in black lace lingerie on bed, seductive pose, soft warm bedroom lighting, candid photo"},
	{"性感", "sexy woman in revealing outfit, sensual pose, soft warm lighting, bedroom selfie, real skin texture"},
}

var (
	selfieMsgRe  = regexp.MustCompile(`\[msg:[^\]]*\][` + jsWS + `]*`)
	selfieFromRe = regexp.MustCompile(`\[From:[^\]]*\][` + jsWS + `]*`)
)

// selfiePrompt is the prompt for the DM's text.
func selfiePrompt(text string) string {
	plain := jsonx.TrimJS(selfieFromRe.ReplaceAllString(selfieMsgRe.ReplaceAllString(text, ""), ""))
	for _, k := range selfieKeywords {
		if strings.Contains(plain, k.keyword) {
			return k.prompt
		}
	}
	return selfieDefault
}

// selfiePath runs `bin selfie local prompt` and returns the first line of
// its output that names a /tmp/ path or a .png / .jpg, if that file is
// there ("" otherwise, or when the run fails).
func selfiePath(ctx context.Context, bin, prompt string) string {
	ctx, cancel := context.WithTimeout(ctx, selfieWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "selfie", "local", prompt).Output()
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(jsonx.TrimJS(jsonx.DecodeUTF8(out)), "\n") {
		if strings.Contains(l, "/tmp/") || strings.Contains(l, ".png") || strings.Contains(l, ".jpg") {
			p := jsonx.TrimJS(l)
			if _, err := os.Stat(p); err == nil {
				return p
			}
			return ""
		}
	}
	return ""
}

// dmSelfie is the shortcut for the owner's DM (true: answered); false
// leaves the turn to run.
func (b *Bot) dmSelfie(m inboundMessage) bool {
	if m.isGuild || !chanops.SelfieAsk(m.text, true) || !isOwner(m.userID) {
		return false
	}
	b.s.cfg.Logf("[DiscordBridge] NSFW selfie request detected from owner in DM, using local model")
	bin := selfieBinary
	if b.s.cfg.SelfieBin != "" {
		bin = b.s.cfg.SelfieBin
	}
	p := selfiePath(b.ctx, bin, selfiePrompt(m.text))
	if p == "" {
		return false
	}
	selfieSend(b, m.channelID, p)
	return true
}

// selfieSend is the photo send (tests replace it: the bot there never
// logged in).
var selfieSend = func(b *Bot, channelID, path string) {
	b.sendPathFile(channelID, path, "来啦~ 😏", "sendPhoto", "[photo]")
}
