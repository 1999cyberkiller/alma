package dingtalk

// routes.go is /api/dingtalk/*, the settings page's test, and the sends
// of `astra-app send` (chatsend) and cron delivery.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the routes' group name.
const Group = "dingtalk"

// Register adds the routes. Node has none of them, so every one answers.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/dingtalk/status", Group, false, s.serveStatus)
	r.Handle(http.MethodPost, "/api/dingtalk/restart", Group, false, s.serveRestart)
	r.Handle(http.MethodPost, "/api/settings/test-dingtalk", Group, true, s.serveTest)
	r.Handle(http.MethodPost, "/api/dingtalk/chats/:chatId/send", Group, true, s.serveSend)
}

func (s *Service) serveStatus(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, http.StatusOK, s.Status())
	return nil
}

func (s *Service) serveRestart(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.Restart()
	httpx.JSON(w, r, http.StatusOK, obj("ok", true))
	return nil
}

// serveTest is {clientId, clientSecret} → {ok} or {ok:false, error}; a
// missing field is the saved one's.
func (s *Service) serveTest(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	in, _ := httpx.JSONBody(r, raw, over)
	id, secret := str(in.Val("clientId")), str(in.Val("clientSecret"))
	if id == "" || secret == "" {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		saved := ReadSettings(s.settings(ctx))
		cancel()
		if id == "" {
			id = saved.ClientID
		}
		if secret == "" {
			secret = saved.ClientSecret
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.Test(ctx, id, secret); err != nil {
		httpx.JSON(w, r, http.StatusOK, obj("ok", false, "error", err.Error()))
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, obj("ok", true))
	return nil
}

// serveSend is {text, markdown?, filePath?}: `alma dingtalk send`.
func (s *Service) serveSend(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	in, ok := httpx.JSONBody(r, raw, over)
	if !ok || in == nil {
		httpx.Error(w, r, http.StatusBadRequest, "JSON body required")
		return nil
	}
	req := obj("chatId", router.Param(r, "chatId"))
	switch {
	case str(in.Val("filePath")) != "":
		kind := "document"
		if isImage(str(in.Val("filePath"))) {
			kind = "photo"
		}
		req.Set("kind", kind)
		req.Set("filePath", in.Val("filePath"))
		req.Set("caption", in.Val("text"))
	case strings.TrimSpace(str(in.Val("text"))) != "":
		kind := "text"
		if in.Val("markdown") == true {
			kind = "markdown"
		}
		req.Set("kind", kind)
		req.Set("text", in.Val("text"))
	default:
		httpx.Error(w, r, http.StatusBadRequest, "text or filePath required")
		return nil
	}
	out, _ := s.ChatSend(r.Context(), req)
	switch {
	case out.Val("inactive") == true:
		httpx.Error(w, r, http.StatusBadRequest, "DingTalk bot not active")
	case out.Val("sent") == true:
		httpx.JSON(w, r, http.StatusOK, obj("ok", true))
	default:
		httpx.JSON(w, r, http.StatusInternalServerError, obj("error", out.Val("message")))
	}
	return nil
}

// ChatSend is chatsend.Service.Dingtalk: {chatId, kind, text?, filePath?,
// caption?} → {inactive}, {sent} or {failed, message}. ok is always true:
// Node has no DingTalk to hand a send to.
func (s *Service) ChatSend(ctx context.Context, req *jsonx.Object) (*jsonx.Object, bool) {
	api := s.Running()
	if api == nil {
		return obj("inactive", true), true
	}
	chatID := jsonx.ToString(req.Val("chatId"))
	if chatID == "" {
		return obj("failed", true, "message", "chatId required"), true
	}
	t := s.TargetFor(chatID)
	// A send of its own never answers a message: the robot sends it.
	t.Webhook = ""
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var err error
	switch kind := str(req.Val("kind")); kind {
	case "text":
		err = api.SendText(ctx, t, str(req.Val("text")))
	case "markdown":
		err = api.SendMarkdown(ctx, t, "", str(req.Val("text")))
	case "photo", "document", "video", "voice":
		p := str(req.Val("filePath"))
		if p == "" {
			err = errors.New("filePath required")
			break
		}
		if c := strings.TrimSpace(str(req.Val("caption"))); c != "" {
			if err = api.SendText(ctx, t, c); err != nil {
				break
			}
		}
		if kind == "photo" && isImage(p) {
			err = api.SendImage(ctx, t, p)
		} else {
			err = api.SendFile(ctx, t, p)
		}
	default:
		err = errors.New("unknown send kind")
	}
	if err != nil {
		return obj("failed", true, "message", err.Error()), true
	}
	return obj("sent", true), true
}

// CronSend is cron delivery: the job's result, as markdown.
func (s *Service) CronSend(ctx context.Context, chatID, text string) error {
	out, _ := s.ChatSend(ctx, obj("chatId", chatID, "kind", "markdown", "text", text))
	switch {
	case out.Val("inactive") == true:
		return errors.New("DingTalk bot not active")
	case out.Val("failed") == true:
		return errors.New(jsonx.ToString(out.Val("message")))
	}
	return nil
}
