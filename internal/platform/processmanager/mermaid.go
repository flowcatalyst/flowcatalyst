package processmanager

import (
	"fmt"
	"slices"
	"strings"
)

// GenerateMermaid deterministically generates a Mermaid v12-safe stateDiagram-v2
// from a validated Process Manager Graph.
//
// Hygiene rules (matching docs.flowcatalyst.tech Mermaid v12 verification):
//   - State IDs use underscores instead of hyphens where Mermaid prefers simple ids,
//     or state aliases.
//   - Transition labels never contain literal "->" or bare ":" (event/job codes use
//     Unicode ratio colon "∶" U+2236 so Mermaid v12's lexer never misparses them).
//   - Global ANY_ACTIVE handlers are rendered in a clean note rather than drawing
//     spaghetti edges from every state.
func GenerateMermaid(g Graph) string {
	var b strings.Builder
	b.WriteString("stateDiagram-v2\n")

	order := canonicalStateOrder(g)

	// Start edges: any START_IF_MISSING trigger.
	var startEdges []string
	for _, tr := range g.Triggers {
		if tr.WhenMissing != WhenMissingStart {
			continue
		}
		targets := triggerTargets(tr)
		if len(targets) == 0 {
			targets = []string{g.InitialState}
		}
		label := formatTriggerLabel(tr)
		for _, to := range targets {
			startEdges = append(startEdges, fmt.Sprintf("    [*] --> %s : %s\n", mermaidID(to), label))
		}
	}
	if len(startEdges) == 0 {
		startEdges = append(startEdges, fmt.Sprintf("    [*] --> %s\n", mermaidID(g.InitialState)))
	}
	slices.Sort(startEdges)
	startEdges = slices.Compact(startEdges)
	for _, line := range startEdges {
		b.WriteString(line)
	}

	// State-to-state edges from non-ANY_ACTIVE triggers, barriers, and timeouts.
	var edges []string
	var anyActiveNotes []string
	for _, tr := range g.Triggers {
		isAny := slices.Contains(tr.From, FromAnyActive)
		targets := triggerTargets(tr)
		label := formatTriggerLabel(tr)
		if isAny {
			anyActiveNotes = append(anyActiveNotes, fmt.Sprintf("    %% ANY_ACTIVE: %s => %s\n", tr.EventType, strings.Join(targets, ", ")))
			for _, to := range targets {
				// Show a clean self-contained edge from a virtual note / initial state only in note.
				_ = to
			}
		}
		for _, f := range tr.From {
			if f == FromStart || f == FromAnyActive {
				continue
			}
			for _, to := range targets {
				edges = append(edges, fmt.Sprintf("    %s --> %s : %s\n", mermaidID(f), mermaidID(to), label))
			}
		}
	}

	for _, bar := range g.Barriers {
		lbl := bar.Label
		if lbl == "" {
			flags := slices.Clone(bar.RequireAll)
			slices.Sort(flags)
			lbl = fmt.Sprintf("all(%s)", strings.Join(flags, ", "))
		}
		if len(bar.Dispatch) > 0 {
			lbl += " / dispatch " + formatJobCodes(declarativeJobCodes(bar.Dispatch))
		}
		edges = append(edges, fmt.Sprintf("    %s --> %s : %s\n", mermaidID(bar.State), mermaidID(bar.To), sanitizeMermaidLabel(lbl)))
	}

	for _, name := range order {
		sp := g.States[name]
		if sp.Timeout != nil {
			lbl := sp.Timeout.Label
			if lbl == "" {
				lbl = "timeout " + sp.Timeout.After
			}
			if len(sp.Timeout.Dispatch) > 0 {
				lbl += " / dispatch " + formatJobCodes(declarativeJobCodes(sp.Timeout.Dispatch))
			}
			edges = append(edges, fmt.Sprintf("    %s --> %s : %s\n", mermaidID(name), mermaidID(sp.Timeout.To), sanitizeMermaidLabel(lbl)))
		}
	}

	slices.Sort(edges)
	edges = slices.Compact(edges)
	for _, line := range edges {
		b.WriteString(line)
	}

	// Render ANY_ACTIVE transitions cleanly as edges from a note / to target states.
	var anyEdges []string
	for _, tr := range g.Triggers {
		if !slices.Contains(tr.From, FromAnyActive) {
			continue
		}
		label := "any active, " + formatTriggerLabel(tr)
		// Connect from initialState only as a visual anchor if there are >3 active states,
		// or connect each active non-terminal state if <=3 active states.
		active := activeStateNames(g, order)
		if len(active) <= 3 {
			for _, st := range active {
				for _, to := range triggerTargets(tr) {
					anyEdges = append(anyEdges, fmt.Sprintf("    %s --> %s : %s\n", mermaidID(st), mermaidID(to), label))
				}
			}
		} else {
			for _, to := range triggerTargets(tr) {
				anyEdges = append(anyEdges, fmt.Sprintf("    note right of %s : %s\n", mermaidID(to), label))
			}
		}
	}
	slices.Sort(anyEdges)
	anyEdges = slices.Compact(anyEdges)
	for _, line := range anyEdges {
		b.WriteString(line)
	}

	// Terminal exits.
	for _, name := range order {
		if g.States[name].Terminal {
			fmt.Fprintf(&b, "    %s --> [*]\n", mermaidID(name))
		}
	}

	_ = anyActiveNotes
	return b.String()
}

// GenerateChoreographyMermaid generates a system-level flowchart LR showing
// Source Apps -> Events -> Process Manager -> Dispatch Jobs -> Target Connections/Apps.
func GenerateChoreographyMermaid(g Graph, ownerApp string) string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	pmNode := "pm_" + mermaidID(strings.ReplaceAll(g.Code, ":", "_"))
	fmt.Fprintf(&b, "    %s([\"%s\"])\n", pmNode, sanitizeFlowLabel(g.Name))

	events := g.SubscribedEventTypes()
	for i, ev := range events {
		appSeg := strings.SplitN(ev, ":", 2)[0]
		srcNode := fmt.Sprintf("src_%d", i)
		fmt.Fprintf(&b, "    %s[\"%s\"] -->|%s| %s\n",
			srcNode, sanitizeFlowLabel(appSeg), sanitizeFlowLabel(ev), pmNode)
	}

	codes := g.AllEmittedDispatchCodes()
	for i, dc := range codes {
		tgtLabel := strings.SplitN(dc, ":", 2)[0]
		if dt, ok := g.DispatchTargetFor(dc); ok && dt.Connection != "" {
			tgtLabel = dt.Connection
		}
		dstNode := fmt.Sprintf("dst_%d", i)
		fmt.Fprintf(&b, "    %s -->|%s| %s[\"%s\"]\n",
			pmNode, sanitizeFlowLabel(dc), dstNode, sanitizeFlowLabel(tgtLabel))
	}
	_ = ownerApp
	return b.String()
}

func canonicalStateOrder(g Graph) []string {
	var nonTerm, term []string
	for name, sp := range g.States {
		if name == g.InitialState {
			continue
		}
		if sp.Terminal {
			term = append(term, name)
		} else {
			nonTerm = append(nonTerm, name)
		}
	}
	slices.Sort(nonTerm)
	slices.Sort(term)
	out := make([]string, 0, len(g.States))
	if _, ok := g.States[g.InitialState]; ok {
		out = append(out, g.InitialState)
	}
	out = append(out, nonTerm...)
	out = append(out, term...)
	return out
}

func activeStateNames(g Graph, order []string) []string {
	var out []string
	for _, n := range order {
		if !g.States[n].Terminal {
			out = append(out, n)
		}
	}
	return out
}

func triggerTargets(tr TriggerSpec) []string {
	if tr.Mode == TriggerModeDeclarative && tr.Transition != nil {
		return []string{tr.Transition.To}
	}
	out := slices.Clone(tr.AllowedNextStates)
	slices.Sort(out)
	return slices.Compact(out)
}

func declarativeJobCodes(jobs []DeclarativeJob) []string {
	out := make([]string, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.Code)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func formatTriggerLabel(tr TriggerSpec) string {
	lbl := strings.ReplaceAll(tr.EventType, ":", "∶")
	var jobs []string
	if tr.Mode == TriggerModeDeclarative && tr.Transition != nil {
		jobs = declarativeJobCodes(tr.Transition.Dispatch)
	} else {
		jobs = slices.Clone(tr.EmitsDispatchCodes)
		slices.Sort(jobs)
		jobs = slices.Compact(jobs)
	}
	if len(jobs) > 0 {
		lbl += " / dispatch " + formatJobCodes(jobs)
	}
	return sanitizeMermaidLabel(lbl)
}

func formatJobCodes(codes []string) string {
	safe := make([]string, len(codes))
	for i, c := range codes {
		safe[i] = strings.ReplaceAll(c, ":", "∶")
	}
	return strings.Join(safe, ", ")
}

func mermaidID(name string) string {
	return strings.ReplaceAll(name, "-", "_")
}

func sanitizeMermaidLabel(s string) string {
	s = strings.ReplaceAll(s, "-->", " to ")
	s = strings.ReplaceAll(s, "->", " to ")
	s = strings.ReplaceAll(s, ":", "∶")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func sanitizeFlowLabel(s string) string {
	s = strings.ReplaceAll(s, "\"", "'")
	s = strings.ReplaceAll(s, "|", "/")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}
