package api

import (
	"slices"
	"strings"
)

// runNotes are the fixed texts that a run collects step by step; they stand before the replies of its commands.
var runNotes = []string{stoppedForBackupDetail, hibernatingDetail, notRunningDetail, commandRejectedDetail}

// rejectionPrefixes start the replies of a server that did not carry a command out.
var rejectionPrefixes = []string{
	"Unknown command",
	"Unknown or incomplete command",
	"Incorrect argument for command",
	"An unexpected error occurred trying to execute that command",
	"An internal error occurred while attempting to perform this command",
}

func rejectedCommand(reply string) bool {
	return strings.Contains(reply, "<--[HERE]") ||
		slices.ContainsFunc(rejectionPrefixes, func(prefix string) bool { return strings.HasPrefix(reply, prefix) })
}

// joinDetail shortens earlier, to no less than half of the room, so that ending is kept.
func joinDetail(earlier, ending string) string {
	return truncateUTF8(earlier, max(maxScheduleDetail/2, maxScheduleDetail-len(ending))) + ending
}

func splitNotes(detail string) (notes []string, replies string) {
	for {
		i := slices.IndexFunc(runNotes, func(note string) bool { return detail == note || strings.HasPrefix(detail, note+"; ") })
		if i < 0 {
			return notes, detail
		}
		notes = append(notes, runNotes[i])
		detail = strings.TrimPrefix(detail[len(runNotes[i]):], "; ")
	}
}

func addNote(detail, note string) string {
	notes, replies := splitNotes(detail)
	if slices.Contains(notes, note) {
		return detail
	}
	notes = append(notes, note)
	if replies != "" {
		notes = append(notes, replies)
	}
	return strings.Join(notes, "; ")
}

func addReply(detail, reply string) string {
	if detail == "" || reply == "" {
		return detail + reply
	}
	return joinDetail(detail, "; "+reply)
}

// runResult is the result of a run that got through its steps.
func runResult(s *Schedule, detail string) string {
	notes, _ := splitNotes(detail)
	passedOver := slices.Contains(notes, hibernatingDetail) || slices.Contains(notes, notRunningDetail)
	switch {
	case slices.Contains(notes, commandRejectedDetail):
		return ScheduleFailed
	case passedOver && !slices.ContainsFunc(s.Steps, worksWhileDown):
		return ScheduleSkipped
	}
	return ScheduleOK
}

// worksWhileDown reports a step that also does its work on a hibernating or stopped server.
func worksWhileDown(step ScheduleStep) bool {
	return !slices.Contains([]string{StepCommand, StepDelay, StepRestart}, step.Type)
}
