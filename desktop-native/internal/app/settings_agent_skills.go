package app

// Settings → General → "Install Alma's skills for coding agents": on, each
// of Alma's skills has its own check under the switch, so a user can keep
// some out of the agents' folders (general.agentSkillsOff, their names;
// electron/herdr/send-skill.ts agentSkillsOff). A skill unchecked is not
// installed and Alma's copy of it goes (Discord: royce).

import (
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const agentSkillsOffPath = "general.agentSkillsOff"

// agentSkillItems are the skills in send-skill.ts AGENT_SKILL_NAMES order;
// astra-app-computer-use only where Alma's helper runs.
func agentSkillItems(cu bool) [][2]string {
	items := [][2]string{
		{"astra-app-send-file", i18n.T("settings.general.agentSkill.sendFile", "Send files and widgets to the chat")},
		{"astra-app-swarm", i18n.T("settings.general.agentSkill.swarm", "Swarm")},
		{"astra-app-lead", i18n.T("settings.general.agentSkill.lead", "Lead")},
		{"astra-app-legion", i18n.T("settings.general.agentSkill.legion", "Legion")},
	}
	if cu {
		items = append(items, [2]string{"astra-app-computer-use", i18n.T("settings.general.agentSkill.computerUse", "Computer use")})
	}
	return items
}

// agentSkillsOff is the stored list, names only.
func (s *settingsWindow) agentSkillsOff() []string {
	var out []string
	switch v := s.get(agentSkillsOffPath).(type) {
	case []any:
		for _, x := range v {
			if n, ok := x.(string); ok {
				out = append(out, n)
			}
		}
	case []string:
		out = append(out, v...)
	}
	return out
}

// agentSkillsRow is the switch, and with it on, a check for each skill.
func (s *settingsWindow) agentSkillsRow(c *ui.Context, p *theme.Palette, cu bool) {
	const path = "general.installAgentSkills"
	title := i18n.T("settings.general.installAgentSkills", "Install Alma's skills for coding agents")
	on := s.on(path)
	spec := sRowSpec{title: title, reset: s.resetFor(path), control: func() {
		if sSwitch(c, p, title, on) {
			s.flip(path)
		}
	}}
	if on {
		spec.below = func() {
			off := s.agentSkillsOff()
			ui.Column(c.Key("agent-skills")).Gap(sgStackY).Children(func() {
				for _, it := range agentSkillItems(cu) {
					name := it[0]
					if sCheckbox(c.Key("agent-skill-"+name), p, it[1], !slices.Contains(off, name), false) {
						s.set(agentSkillsOffPath, agentSkillsToggled(off, name))
					}
				}
			})
		}
	}
	a2Mark(c, p, "settings-general-agent-skills", sRowOf(c.Key(path), p, spec))
}

// agentSkillsToggled is off with name checked again when it is there, else
// unchecked: the list as settings store it.
func agentSkillsToggled(off []string, name string) []any {
	next := []any{}
	for _, n := range off {
		if n != name {
			next = append(next, n)
		}
	}
	if !slices.Contains(off, name) {
		next = append(next, name)
	}
	return next
}
