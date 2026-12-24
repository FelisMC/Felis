package updates

type Policy string

const (
	PolicyPinned Policy = "pinned"

	PolicyNotify Policy = "notify"
)

type Component struct {
	Name    string
	Current Version
	Policy  Policy
}

type ActionKind string

const (
	ActionNone   ActionKind = "none"
	ActionPinned ActionKind = "pinned"
	ActionNotify ActionKind = "notify"
)

type Action struct {
	Component   string
	Current     Version
	Latest      Version
	LatestKnown bool
	Policy      Policy
	Kind        ActionKind
}

// PlanUpdates preserves input order and reports only stable upgrades.
func PlanUpdates(components []Component, latest map[string]Version) []Action {
	actions := make([]Action, 0, len(components))
	for _, c := range components {
		lv, known := latest[c.Name]
		a := Action{Component: c.Name, Current: c.Current, Latest: lv, LatestKnown: known, Policy: c.Policy}
		switch {
		case c.Policy == PolicyPinned:
			a.Kind = ActionPinned
		case known && lv.After(c.Current) && !lv.IsPrerelease():
			a.Kind = ActionNotify
		default:
			a.Kind = ActionNone
		}
		actions = append(actions, a)
	}
	return actions
}
