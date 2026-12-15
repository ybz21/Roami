package ttyraw

// LineDiscipline captures the terminal line-discipline state relevant to signal handling.
type LineDiscipline struct {
	Signals   bool
	Canonical bool
	IntrChar  byte
	SuspChar  byte
}
