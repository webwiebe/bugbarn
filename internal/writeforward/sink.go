package writeforward

import "context"

// sink is where a Spool delivers its records: the writer over HTTP, or the Redis
// write queue the writer consumes (spec 007). The Spool keeps the file, the
// cursor and the drain loop; a sink takes one record at a time.
type sink interface {
	// send delivers one spooled request. A nil return acks the record, and the
	// cursor moves past it, so a record that can never be delivered (corrupt, or
	// rejected for good) also returns nil. An error keeps the record for a retry.
	send(ctx context.Context, rec spooledRequest) error

	// refuse returns why a request is turned away at the door, before it is
	// spooled, or "" when the sink will take it.
	refuse(path string, headers map[string]string) string
}
