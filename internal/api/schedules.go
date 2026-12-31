package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // embed timezone data for hosts without zoneinfo
	"unicode/utf8"
)

// Step types, in the order the panel lists them.
const (
	StepCommand = "command"
	StepDelay   = "delay"
	StepStart   = "start"
	StepStop    = "stop"
	StepRestart = "restart"
	StepKill    = "kill"
	StepBackup  = "backup"
)

// LastResult is empty while a run is in progress.
const (
	ScheduleOK      = "ok"
	ScheduleSkipped = "skipped"
	ScheduleFailed  = "failed"
	// ScheduleMissed drops runs older than scheduleMissGrace instead of executing them hours late.
	ScheduleMissed = "missed"
)

const (
	maxSchedulesPerServer = 20
	maxScheduleLabel      = 64
	// maxScheduleDetail is measured in bytes.
	maxScheduleDetail    = 500
	minPowerEveryMinutes = 60
	maxScheduleSteps     = 10
	maxDelaySeconds      = 3600
	maxScheduleRuns      = 10000
)

var (
	// scheduleEveryMinutes divides a day so runs keep the same local clock times each day.
	scheduleEveryMinutes = []int{1, 5, 10, 15, 30, 60, 120, 180, 240, 360, 480, 720}
	scheduleWarnMinutes  = []int{0, 1, 5, 10, 15, 30}
)

var (
	ErrScheduleLimit   = errors.New("schedule limit reached")
	ErrScheduleRunning = errors.New("schedule is running")
	ErrScheduleChanged = errors.New("schedule changed since it was read")
)

type ScheduleStep struct {
	Type    string `json:"type"`
	Command string `json:"command,omitempty"`
	Seconds int    `json:"seconds,omitempty"`
}

type Schedule struct {
	ID     int64          `json:"id"`
	Server string         `json:"server"`
	Label  string         `json:"label"`
	Steps  []ScheduleStep `json:"steps"`
	// EveryMinutes counts from local midnight; zero uses MinuteOfDay, and Weekdays is a bitmask with bit 0 for Sunday.
	EveryMinutes int    `json:"every_minutes"`
	MinuteOfDay  int    `json:"minute_of_day"`
	Weekdays     int    `json:"weekdays"`
	Timezone     string `json:"timezone"`
	// RunOnceAt makes a one-time schedule that ignores the repeat fields.
	RunOnceAt *time.Time `json:"run_once_at"`
	// MaxRuns=0 repeats without limit; RunCount counts claimed runs, manual ones included.
	MaxRuns  int `json:"max_runs"`
	RunCount int `json:"run_count"`
	// WarnMinutes=0 disables the in-game warning.
	WarnMinutes int  `json:"warn_minutes"`
	Enabled     bool `json:"enabled"`
	// NextRunAt is nil while disabled.
	NextRunAt *time.Time `json:"next_run_at"`
	// RunState is the phase of step RunStep, empty when idle.
	RunState string `json:"run_state"`
	RunStep  int    `json:"run_step"`
	// RunResume is set while a run that stopped the server still has to start it again.
	RunResume  bool       `json:"run_resume"`
	LastRunAt  *time.Time `json:"last_run_at"`
	LastResult string     `json:"last_result"`
	LastDetail string     `json:"last_detail"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	// UpdatedAt changes on every save or automatic disable, and an update applies only while it still matches.
	UpdatedAt time.Time `json:"updated_at"`

	// OwnerID captures ownership at save time; a changed owner invalidates the schedule until saved again.
	OwnerID string `json:"-"`
	// AuthorID last saved the schedule; its schedules stop when it loses access to the server.
	AuthorID string `json:"-"`

	WarnedFor *time.Time `json:"-"`
	RunStepAt *time.Time `json:"-"`
}

// RunPos locates a run: the step index and the phase within that step.
type RunPos struct {
	Step  int
	Phase string
}

type DueSchedule struct {
	Schedule
	ServerOwner string
	// AuthorLostAccess means the account that last saved the schedule may no longer manage the server.
	AuthorLostAccess bool
}

// ServerSchedules uses compare-and-set transitions to prevent duplicate runs across API replicas.
type ServerSchedules interface {
	ListSchedules(ctx context.Context, server string) ([]Schedule, error)
	GetSchedule(ctx context.Context, server string, id int64) (*Schedule, error)
	// CreateSchedule fills ID and CreatedAt, or returns ErrScheduleLimit at the per-server limit.
	CreateSchedule(ctx context.Context, s *Schedule, limit int) error
	// UpdateSchedule clears the warning marker and refuses changes during a run, except that switching an enabled s off ends a waiting run and starts again a server it stopped.
	UpdateSchedule(ctx context.Context, s *Schedule) error
	// DeleteSchedule refuses deletion during a run, except while it waits without having taken the server down.
	DeleteSchedule(ctx context.Context, server string, id int64) error

	// DueSchedules includes enabled live-server schedules due by horizon and all runs in progress.
	DueSchedules(ctx context.Context, horizon time.Time) ([]DueSchedule, error)
	// RepeatingAfter lists the idle, enabled, repeating schedules with runs left whose next run is after now or missing.
	RepeatingAfter(ctx context.Context, now time.Time) ([]Schedule, error)
	// RescheduleRun moves the next run of an idle schedule from one time, nil for a missing one, to another and clears the warning marker.
	RescheduleRun(ctx context.Context, id int64, from *time.Time, to time.Time) (bool, error)
	// RestoreMissedOnce switches on again the one-time schedules that a clock ahead of now recorded as missed and nobody saved since.
	RestoreMissedOnce(ctx context.Context, now time.Time) error
	// ScheduleToRun is GetSchedule with what decides whether a manual run may start.
	ScheduleToRun(ctx context.Context, server string, id int64) (*DueSchedule, error)
	// OtherRunsWorking lists the other schedules of server whose run is past waiting for its turn or a delay.
	OtherRunsWorking(ctx context.Context, server string, id int64) ([]Schedule, error)
	// DownForBackup lists the servers that a run stops, or found stopped, for a backup it has not started yet.
	DownForBackup(ctx context.Context) ([]string, error)
	// ClaimScheduleRun advances next only for a due run, never past a one-time or MaxRuns limit; nil due starts a manual run.
	ClaimScheduleRun(ctx context.Context, id int64, due, next *time.Time, now time.Time) (bool, error)
	// AdvanceScheduleRun requires the run to be at from and records resume and any nonempty result and detail.
	AdvanceScheduleRun(ctx context.Context, id int64, from, to RunPos, resume bool, result, detail string, now time.Time) (bool, error)
	// FinishScheduleRun applies only at from; it disables a used-up schedule and moves a passed next run to next.
	FinishScheduleRun(ctx context.Context, id int64, from RunPos, result, detail string, next *time.Time, now time.Time) (bool, error)
	// CallOffRestarts ends the runs that took server down or would still start it, as skipped unless they recorded a result.
	CallOffRestarts(ctx context.Context, server, detail string) error
	// MissScheduleRun records the expected due run and advances to next, disabling the schedule when next is nil.
	MissScheduleRun(ctx context.Context, id int64, due time.Time, next *time.Time, detail string) (bool, error)
	// WarnScheduleRun marks each due run at most once.
	WarnScheduleRun(ctx context.Context, id int64, due time.Time) (bool, error)
	// DisableSchedule applies only when enabled and idle, recording the reason.
	DisableSchedule(ctx context.Context, id int64, detail string) (bool, error)

	// UnmailedFailures lists the idle schedules, saved under the present owner of their server, whose failed or missed runs await a mail.
	UnmailedFailures(ctx context.Context) ([]Schedule, error)
	// SettleFailures ends that wait: after a mail until a later run succeeds, without one until the next run fails.
	SettleFailures(ctx context.Context, ids []int64, mailed bool) error
}

// scheduleInput defaults Enabled to true.
type scheduleInput struct {
	Label        string         `json:"label"`
	Steps        []ScheduleStep `json:"steps"`
	EveryMinutes int            `json:"every_minutes"`
	MinuteOfDay  int            `json:"minute_of_day"`
	Weekdays     int            `json:"weekdays"`
	Timezone     string         `json:"timezone"`
	RunOnceAt    *time.Time     `json:"run_once_at"`
	MaxRuns      int            `json:"max_runs"`
	WarnMinutes  int            `json:"warn_minutes"`
	Enabled      *bool          `json:"enabled"`
	// UpdatedAt is the revision the client edited; omitted, the update applies to the current one.
	UpdatedAt *time.Time `json:"updated_at"`
}

func badSchedule(format string, a ...any) error {
	return newError(http.StatusBadRequest, "bad_schedule", format, a...)
}

// platformStep turns a bare restart command into a restart step.
func platformStep(st ScheduleStep) ScheduleStep {
	if st.Type == StepCommand && isBareCommand(st.Command, "restart") {
		return ScheduleStep{Type: StepRestart}
	}
	return st
}

func parseSteps(in []ScheduleStep) ([]ScheduleStep, error) {
	if len(in) == 0 || len(in) > maxScheduleSteps {
		return nil, badSchedule("a schedule has 1 to %d steps", maxScheduleSteps)
	}
	out := make([]ScheduleStep, 0, len(in))
	acts, backups := 0, 0
	for i, st := range in {
		n := i + 1
		switch st.Type {
		case StepCommand:
			c, err := normalizeConsoleCommand(st.Command)
			if err != nil {
				return nil, err
			}
			st.Command = c
		case StepDelay:
			if st.Seconds < 1 || st.Seconds > maxDelaySeconds {
				return nil, badSchedule("step %d waits 1 to %d seconds", n, maxDelaySeconds)
			}
		case StepStart, StepStop, StepRestart, StepKill, StepBackup:
		default:
			return nil, badSchedule("step %d must be one of command, delay, start, stop, restart, kill, backup", n)
		}
		if st.Type != StepCommand && strings.TrimSpace(st.Command) != "" {
			return nil, badSchedule("step %d: only a command step takes a command", n)
		}
		if st.Type != StepDelay && st.Seconds != 0 {
			return nil, badSchedule("step %d: only a delay step takes seconds", n)
		}
		if st.Type != StepDelay {
			acts++
		}
		if st.Type == StepBackup {
			backups++
		}
		out = append(out, platformStep(ScheduleStep{Type: st.Type, Command: st.Command, Seconds: st.Seconds}))
	}
	if acts == 0 {
		return nil, badSchedule("a schedule needs a step that is not a delay")
	}
	if backups > 1 {
		return nil, badSchedule("a schedule has at most one backup step")
	}
	return out, nil
}

func validateScheduleTiming(in *scheduleInput, probe Schedule, enabled bool, now time.Time) (minuteOfDay, weekdays int, err error) {
	minuteOfDay, weekdays = in.MinuteOfDay, in.Weekdays
	if in.RunOnceAt != nil {
		switch {
		case in.EveryMinutes != 0:
			return 0, 0, badSchedule("a one-time schedule does not repeat")
		case in.MaxRuns != 0:
			return 0, 0, badSchedule("a one-time schedule runs once; leave max_runs at 0")
		case enabled && !in.RunOnceAt.After(now):
			return 0, 0, badSchedule("run_once_at must be in the future")
		}
		minuteOfDay, weekdays = 0, 0x7f
	}
	switch {
	case in.EveryMinutes == 0:
		if minuteOfDay < 0 || minuteOfDay > 24*60-1 {
			return 0, 0, badSchedule("minute_of_day must be between 0 and 1439")
		}
	case !slices.Contains(scheduleEveryMinutes, in.EveryMinutes):
		return 0, 0, badSchedule("every_minutes must be 0 or one of 1, 5, 10, 15, 30, 60, 120, 180, 240, 360, 480, 720")
	case in.EveryMinutes < minPowerEveryMinutes && probe.powers():
		return 0, 0, badSchedule("a schedule that starts, stops or backs up repeats at most every %d minutes", minPowerEveryMinutes)
	case minuteOfDay != 0:
		return 0, 0, badSchedule("a repeating schedule has no minute_of_day")
	}
	if weekdays < 1 || weekdays > 0x7f {
		return 0, 0, badSchedule("weekdays must name at least one day (bits 0 to 6, Sunday first)")
	}
	if in.MaxRuns < 0 || in.MaxRuns > maxScheduleRuns {
		return 0, 0, badSchedule("max_runs must be between 0 and %d", maxScheduleRuns)
	}
	return minuteOfDay, weekdays, nil
}

func (in *scheduleInput) apply(s *Schedule, now time.Time) error {
	label := strings.TrimSpace(in.Label)
	if utf8.RuneCountInString(label) > maxScheduleLabel {
		return badSchedule("label too long (max %d characters)", maxScheduleLabel)
	}
	if strings.IndexFunc(label, func(c rune) bool { return c < 0x20 || c == 0x7f }) >= 0 {
		return badSchedule("label must be a single line")
	}
	steps, err := parseSteps(in.Steps)
	if err != nil {
		return err
	}
	probe := Schedule{Steps: steps}
	enabled := in.Enabled == nil || *in.Enabled

	minuteOfDay, weekdays, err := validateScheduleTiming(in, probe, enabled, now)
	if err != nil {
		return err
	}
	tz := strings.TrimSpace(in.Timezone)
	if tz == "" || tz == "Local" {
		return badSchedule("timezone must be an IANA zone name such as Asia/Shanghai")
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return badSchedule("unknown timezone %q", tz)
	}
	if !slices.Contains(scheduleWarnMinutes, in.WarnMinutes) {
		return badSchedule("warn_minutes must be one of 0, 1, 5, 10, 15, 30")
	}
	if in.WarnMinutes > 0 && probe.warnStep() == "" {
		return badSchedule("only a schedule that stops, restarts or backs up the server warns the players")
	}

	s.Label, s.Steps = label, steps
	s.EveryMinutes, s.MinuteOfDay, s.Weekdays = in.EveryMinutes, minuteOfDay, weekdays
	s.Timezone, s.WarnMinutes, s.MaxRuns = tz, in.WarnMinutes, in.MaxRuns
	s.RunOnceAt = nil
	if in.RunOnceAt != nil {
		s.RunOnceAt = new(in.RunOnceAt.UTC())
	}
	s.Enabled = enabled
	return nil
}

// applyTo is apply for a schedule of rec, which takes no commands or player warnings when it is a program.
func (in *scheduleInput) applyTo(rec *ServerRecord, s *Schedule, now time.Time) error {
	commands := slices.ContainsFunc(in.Steps, func(st ScheduleStep) bool { return st.Type == StepCommand })
	if rec.Program && (commands || in.WarnMinutes > 0) {
		return badSchedule("a program has no game console, so its schedules take no command steps and warn no players")
	}
	return in.apply(s, now)
}

// powers reports whether a step starts, stops or backs up the server.
func (s *Schedule) powers() bool {
	return slices.ContainsFunc(s.Steps, func(st ScheduleStep) bool {
		return st.Type != StepCommand && st.Type != StepDelay
	})
}

// warnStep is the first step that takes the server down, which words the in-game warning.
func (s *Schedule) warnStep() string {
	for _, st := range s.Steps {
		switch st.Type {
		case StepStop, StepRestart, StepKill, StepBackup:
			return st.Type
		}
	}
	return ""
}

// announcedStep is the step that the players were told of and that has not begun, or empty.
func (s *Schedule) announcedStep() string {
	if s.WarnMinutes == 0 && s.RunState != phaseRestartNotice {
		return ""
	}
	switch s.RunState {
	case "":
		if s.WarnedFor != nil && s.NextRunAt != nil && s.WarnedFor.Equal(*s.NextRunAt) {
			return s.warnStep()
		}
	case phaseQueued, phaseDelaying, phaseRestartNotice:
		ahead := Schedule{Steps: s.Steps[min(s.RunStep, len(s.Steps)):]}
		return ahead.warnStep()
	}
	return ""
}

// upcoming is the next run after a moment, or nil when the schedule has none left.
func (s *Schedule) upcoming(after time.Time) *time.Time {
	if t := s.nextRun(after); !t.IsZero() {
		return &t
	}
	return nil
}

func (s *Schedule) nextRun(after time.Time) time.Time {
	if s.RunOnceAt != nil {
		if s.RunOnceAt.After(after) {
			return *s.RunOnceAt
		}
		return time.Time{}
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		loc = time.UTC // fall back to UTC if a saved zone disappears
	}
	y, m, d := after.In(loc).Date()
	// Where a clock change skips midnight, tomorrow's run moves to today and may have passed, which leaves the one eight days on.
	for day := d; day <= d+8; day++ {
		if s.Weekdays&(1<<time.Date(y, m, day, 12, 0, 0, 0, loc).Weekday()) == 0 {
			continue
		}
		var minutes []int
		if s.EveryMinutes > 0 {
			for at := 0; at < 24*60; at += s.EveryMinutes {
				minutes = append(minutes, at)
			}
		} else {
			minutes = []int{s.MinuteOfDay}
		}
		var next time.Time
		for _, at := range minutes {
			t := wallTime(time.Date(y, m, day, at/60, at%60, 0, 0, time.UTC), loc)
			if !t.After(after) && s.EveryMinutes > 0 && s.EveryMinutes <= 60 {
				t = secondOccurrence(t, loc)
			}
			if t.After(after) && (next.IsZero() || t.Before(next)) {
				next = t
			}
		}
		if !next.IsZero() {
			return next
		}
	}
	return time.Time{}
}

// secondOccurrence is the next time the clock shows what it shows at t, when a clock change repeats it, and otherwise t.
func secondOccurrence(t time.Time, loc *time.Location) time.Time {
	_, now := t.In(loc).Zone()
	_, later := t.Add(3 * time.Hour).In(loc).Zone()
	second := t.Add(time.Duration(now-later) * time.Second)
	if now > later && second.In(loc).Format(time.TimeOnly) == t.In(loc).Format(time.TimeOnly) {
		return second
	}
	return t
}

// wallTime reads the clock time of clock in loc: before the gap when a clock change skips it, at its first occurrence when it repeats.
func wallTime(clock time.Time, loc *time.Location) time.Time {
	read := func(t time.Time) time.Time {
		t = t.In(loc)
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
	}
	t := time.Date(clock.Year(), clock.Month(), clock.Day(), clock.Hour(), clock.Minute(), 0, 0, loc)
	if skipped := read(t).Sub(clock); skipped > 0 {
		return t.Add(-skipped)
	}
	_, before := t.Add(-3 * time.Hour).Zone()
	_, now := t.Zone()
	if first := t.Add(-time.Duration(before-now) * time.Second); before > now && read(first).Equal(clock) {
		return first
	}
	return t
}

func normalizeConsoleCommand(raw string) (string, error) {
	command := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
	if command == "" {
		return "", newError(http.StatusBadRequest, "bad_request", "command is required")
	}
	if len(command) > maxConsoleCommandLen {
		return "", newError(http.StatusBadRequest, "bad_request",
			"command too long (max %d bytes)", maxConsoleCommandLen)
	}
	if strings.IndexFunc(command, func(c rune) bool { return c < 0x20 }) >= 0 {
		return "", newError(http.StatusBadRequest, "bad_request",
			"command must be a single line (no control characters)")
	}
	return command, nil
}
