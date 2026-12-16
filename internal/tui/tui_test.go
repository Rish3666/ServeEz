package tui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestStrFltIntAccessors(t *testing.T) {
	if strOf("x") != "x" || strOf(3) != "" {
		t.Fatal("strOf failed")
	}
	if fltOf(1.5) != 1.5 || fltOf(3) != 3 {
		t.Fatal("fltOf failed")
	}
	if intOf(2.9) != 2 || intOf(7) != 7 {
		t.Fatal("intOf failed")
	}
	if u64Of(1<<30) != 1<<30 {
		t.Fatal("u64Of failed")
	}
}

func TestPanelsRegistered(t *testing.T) {
	if len(panelFactories) < 3 {
		t.Fatalf("expected at least 3 panels, got %d", len(panelFactories))
	}
	env := Env{}
	panels := buildPanels(env)
	for _, p := range panels {
		if p.Title() == "" {
			t.Fatal("panel with empty title")
		}
		if p.View() == "" {
			t.Fatal("panel with empty view")
		}
	}
}

func TestClusterPaneSelection(t *testing.T) {
	c := &clusterPane{}
	c.snap = &Snapshot{
		Nodes: []NodeRow{{Name: "a"}, {Name: "b"}},
	}
	// Selection shouldn't move when not focused.
	c.SetFocused(false)
	upd, _ := c.Update(tea.KeyMsg{Type: tea.KeyDown})
	if upd.(*clusterPane).selected != 0 {
		t.Fatal("selection moved while unfocused")
	}
	c.SetFocused(true)
	upd, _ = c.Update(tea.KeyMsg{Type: tea.KeyDown})
	if upd.(*clusterPane).selected != 1 {
		t.Fatal("selection should move down")
	}
}

func TestAppRenderPopulatedAndChatQKey(t *testing.T) {
	app := NewApp("http://localhost:8443")
	snap := &Snapshot{
		ControlURL: "http://localhost:8443",
		FetchedAt:  time.Now(),
		Nodes: []NodeRow{{
			Name: "node-a1", State: "healthy", Health: 95,
			CPU: 32.5, MemPct: 48.0, MemUsed: 4 << 30, MemCap: 8 << 30,
		}},
		Workloads: []WorkloadRow{{
			Name: "api-gateway", Image: "nginx:1.25", Replicas: 2, State: "scheduled", Node: "node-a1",
		}},
	}
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	app.Update(stateMsg{snap: snap})
	view := app.View()
	if view == "" {
		t.Fatal("expected non-empty rendered TUI view")
	}

	// Focus the Chat pane and verify pressing 'q' does not return tea.Quit.
	for i, p := range app.panels {
		if p.Title() == "Chat" {
			app.panels[app.focused].SetFocused(false)
			app.focused = i
			p.SetFocused(true)
			break
		}
	}
	if cmd := app.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}}); cmd != nil {
		if msg := cmd(); msg == tea.Quit() {
			t.Fatal("pressing 'q' inside Chat pane should not quit")
		}
	}
}
