package provider

const (
	FirstTurnPending    = "FIRST_TURN_PENDING"
	WriterConflict      = "SESSION_WRITER_CONFLICT"
	MetadataPending     = "METADATA_PENDING"
	TurnListUnavailable = "TURN_LIST_UNAVAILABLE"
)

// Failure carries stable read semantics alongside the original diagnostic.
type Failure struct {
	Code  string
	Cause error
}

func (f *Failure) Error() string        { return f.Cause.Error() }
func (f *Failure) Unwrap() error        { return f.Cause }
func (f *Failure) ResponseCode() string { return f.Code }
