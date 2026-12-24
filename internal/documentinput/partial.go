package documentinput

// PartialError reports a poll that failed after it had completed work. The
// candidates and the cursor that come with it hold that work: the caller
// stores them as it stores the result of a poll that succeeded and records
// the failure as for any failed poll, so the failure stays visible and the
// next poll goes on after the completed work. Any other error comes without
// candidates and with the cursor the poll started from.
type PartialError struct {
	Err error
}

func (e *PartialError) Error() string { return e.Err.Error() }

func (e *PartialError) Unwrap() error { return e.Err }
