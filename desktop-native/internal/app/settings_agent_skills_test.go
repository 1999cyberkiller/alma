package app

import (
	"reflect"
	"testing"
)

// Each of Alma's skills for coding agents is checked on its own; the
// unchecked ones are general.agentSkillsOff (Discord: royce).
func TestAgentSkillsOffChecks(t *testing.T) {
	s := &settingsWindow{}
	if got := s.agentSkillsOff(); len(got) != 0 {
		t.Fatalf("fresh: %v", got)
	}
	s.set(agentSkillsOffPath, agentSkillsToggled(s.agentSkillsOff(), "duruo-legion"))
	s.set(agentSkillsOffPath, agentSkillsToggled(s.agentSkillsOff(), "duruo-swarm"))
	if got := s.agentSkillsOff(); !reflect.DeepEqual(got, []string{"duruo-legion", "duruo-swarm"}) {
		t.Fatalf("two off: %v", got)
	}
	s.set(agentSkillsOffPath, agentSkillsToggled(s.agentSkillsOff(), "duruo-legion"))
	if got := s.agentSkillsOff(); !reflect.DeepEqual(got, []string{"duruo-swarm"}) {
		t.Fatalf("legion back on: %v", got)
	}
	s.set(agentSkillsOffPath, []any{"duruo-lead", 3, nil})
	if got := s.agentSkillsOff(); !reflect.DeepEqual(got, []string{"duruo-lead"}) {
		t.Fatalf("odd entries: %v", got)
	}
	if n := len(agentSkillItems(false)); n != 4 {
		t.Fatalf("without computer use: %d", n)
	}
	if items := agentSkillItems(true); len(items) != 5 || items[4][0] != "duruo-computer-use" {
		t.Fatalf("with computer use: %v", items)
	}
}
