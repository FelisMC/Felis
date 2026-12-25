package api

// StoppedByHandDetail is the outcome recorded for a scheduled run whose server someone stopped.
const StoppedByHandDetail = stoppedByHandDetail

func ValidateUsername(name string) error { return validateUsername(name) }

func LooksLikeEmail(s string) bool { return looksLikeEmail(s) }
