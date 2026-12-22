package events

import "github.com/hellopoisonx/aim/app/shared/tracing"

// TopicSearchSourceEvents carries lightweight search index change triggers.
//
// It is a TRANSACTION topic: logic publishes the event in the same local
// database transaction as the authoritative mutation, so a search index update
// can never observe a committed change whose trigger was lost. The payload only
// names the source and operation; search re-reads the authoritative record from
// logic through SearchProjectionService before indexing.
const TopicSearchSourceEvents = "aim-search-source-events"

// Search source types (singular internal vocabulary).
const (
	SearchSourceUser              = "user"
	SearchSourceFriend            = "friend"
	SearchSourceConversation      = "conversation"
	SearchSourceMessage           = "message"
	SearchSourceFriendApplication = "friend_application"
)

// Search source operations.
const (
	SearchOpUpsert = "upsert"
	SearchOpDelete = "delete"
)

// SearchSourceChangedEvent announces that one searchable source changed.
type SearchSourceChangedEvent struct {
	tracing.TraceContextFields

	// EventID is the Snowflake id of this change event. It is the event
	// journal identity and the version tie-breaker for same-timestamp updates.
	EventID int64 `json:"event_id"`
	// Op is "upsert" or "delete". A delete carries no body and writes a
	// versioned tombstone directly.
	Op string `json:"op"`
	// SourceType is one of the SearchSource* constants.
	SourceType string `json:"source_type"`
	// SourceID is the stable source key described by the search domain.
	SourceID string `json:"source_id"`
	// OccurredAt is unix milliseconds; deletes use it as the source version.
	OccurredAt int64 `json:"occurred_at"`
}
