package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/soulgrow"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

func (s *Server) newSoulGrowth() *soulgrow.Service {
	st := &providers.Streamer{DB: s.DB}
	if s.Bridge != nil {
		st.ResolveSystemProxy = s.systemProxy
	}
	gen := &toolgen.Service{DB: s.DB, Net: st}
	return &soulgrow.Service{
		DB:        s.DB,
		StateFile: filepath.Join(s.cfg.DataDir, "soul-growth.json"),
		Targets:   s.soulTargets,
		Generate: func(ctx context.Context, system, prompt string) (string, error) {
			db := s.DB()
			if db == nil {
				return "", soulgrow.ErrNoModel
			}
			res, err := toolmodel.Resolve(db, false)
			if err != nil {
				return "", err
			}
			var model string
			if res != nil {
				model, _ = res.Val("model").(string)
			}
			pid, mid, ok := embeddings.ParseModelString(model)
			if !ok {
				// Only custom providers and no tool model: a chat's own.
				if pid, mid, ok = gen.ChatModel(ctx, "", ""); !ok {
					return "", soulgrow.ErrNoModel
				}
			}
			raw, _, err := gen.Text(ctx, pid, mid, system, prompt, toolgen.Usage{Purpose: "tool", MinReasoning: true})
			if errors.Is(err, toolgen.ErrNode) && s.Bridge != nil {
				raw, _, err = s.Bridge.CrystalSmallText(ctx, system, prompt)
			}
			return jsonx.TrimJS(raw), err
		},
	}
}

// soulTargets is Alma in her main chat, and each bot in its own.
func (s *Server) soulTargets(ctx context.Context) []soulgrow.Target {
	var out []soulgrow.Target
	if s.Personal != nil && s.Registry.Enabled(personal.Group) {
		if id := s.Personal.MainThreadID(ctx); id != "" {
			if home, err := os.UserHomeDir(); err == nil {
				out = append(out, soulgrow.Target{ID: "alma", Name: "Alma", ThreadID: id,
					SoulPath: filepath.Join(home, ".config", "astra-app", "SOUL.md")})
			}
		}
	}
	if s.Bots != nil {
		list, err := s.Bots.Registry.ListBots(ctx, false)
		if err != nil {
			return out
		}
		for _, b := range list {
			if b.IsDefault || !b.Enabled || b.SoulPath == "" || b.DmThreadID == nil || *b.DmThreadID == "" {
				continue
			}
			out = append(out, soulgrow.Target{ID: b.ID, Name: b.Name, ThreadID: *b.DmThreadID, SoulPath: b.SoulPath})
		}
	}
	return out
}
