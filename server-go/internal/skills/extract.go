package skills

// G12: what skill extraction (electron/skill-extraction.ts, run by Go's
// after-turn pipeline, internal/afterturn/skill.go) reads from and writes to
// skillsManager: the cache (getAllSkills for the analysis prompt's existing
// skills, getSkillByName for an update), the personal skills directory
// (ensurePersonalSkillsDir) and the refresh after a save, followed by the
// skills_refreshed broadcast. Go's cache stands in for Node's: both are the
// last loadSkills of their process (startup, a turn, a route), refreshed
// without a workspace after a save. Node's own cache, which its turns and
// the Skill tool still read, is refreshed through the skills bridge.

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

var errNoDB = errors.New("skills: no database")

// Cache is skillsManager's map: its skills in insertion order (what
// getSkillByName searches) and by sortOrder (getAllSkills). The objects are
// copies. The first call loads it as Node's startup loadSkills() did.
func (s *Service) Cache(ctx context.Context) (inOrder, sorted []*jsonx.Object, err error) {
	db := s.db()
	if db == nil {
		return nil, nil, errNoDB
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLoaded(ctx, db); err != nil {
		return nil, nil, err
	}
	for _, id := range s.order {
		inOrder = append(inOrder, s.byID[id].Clone())
	}
	for _, sk := range s.sorted() {
		sorted = append(sorted, sk.Clone())
	}
	return inOrder, sorted, nil
}

// PersonalDir is ensurePersonalSkillsDir and getPersonalSkillsPath.
func (s *Service) PersonalDir() (string, error) {
	home, err := s.home()
	if err != nil || home == "" {
		return "", errors.New("skills: no home directory")
	}
	p := filepath.Join(home, ".config", "astra-app", "skills")
	if _, err := os.Stat(p); err != nil {
		if err := os.MkdirAll(p, 0o777); err != nil {
			return "", err
		}
		log.Printf("[Skills] Created personal skills directory: %s", p)
	}
	return p, nil
}

// Reload is skillsManager.refresh(workspacePath || undefined): Go's cache
// is reloaded now and Node's is told to reload too. The workspace is the
// chat's, so a skill saved into its .alma/skills is in the reloaded cache
// (Discord: cgyy — a refresh without it lost every project skill, and an
// update to one failed with "Saved skill not found after refresh").
func (s *Service) Reload(ctx context.Context, workspacePath string) error {
	db := s.db()
	if db == nil {
		return errNoDB
	}
	ws := wsKey{}
	if workspacePath != "" {
		ws = wsKey{kind: 2, s: workspacePath}
	}
	s.mu.Lock()
	_, err := s.load(ctx, db, ws, true)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	rf := jsonx.NewObject()
	if workspacePath != "" {
		rf.Set("workspacePath", workspacePath)
	}
	e := jsonx.NewObject()
	e.Set("refresh", rf)
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.idleIndex(c, e)
	if err := s.Bridge.SkillsEffect(c, e); err != nil {
		log.Printf("[skills] Node bridge: %v", err)
	}
	return nil
}

// BroadcastRefreshed sends skills_refreshed with getAllSkills' metadata on
// /ws/skills: from Go when it owns the socket (G9), else through Node.
func (s *Service) BroadcastRefreshed() {
	s.mu.Lock()
	list := metaList(s.sorted())
	s.mu.Unlock()
	if s.Broadcast != nil {
		s.Broadcast("skills_refreshed", list)
		return
	}
	e := jsonx.NewObject()
	e.Set("broadcast", event("skills_refreshed", list))
	s.effect(e)
}

// TurnSkills (G7 6c(b) group 2) is prepareTurn's
// skillsManager.loadSkills(workspacePath || undefined) followed by
// getAllSkills(): copies, in sortOrder.
func (s *Service) TurnSkills(ctx context.Context, workspacePath string) ([]*jsonx.Object, error) {
	db := s.db()
	if db == nil {
		return nil, errNoDB
	}
	ws := wsKey{}
	if workspacePath != "" {
		ws = wsKey{kind: 2, s: workspacePath}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.load(ctx, db, ws, false); err != nil {
		return nil, err
	}
	var out []*jsonx.Object
	for _, sk := range s.sorted() {
		out = append(out, sk.Clone())
	}
	return out, nil
}
