package events

import "github.com/hellopoisonx/aim/app/shared/tracing"

// TopicDeadLetter carries messages a consumer gave up on instead of leaving
// them for redelivery. It is a NORMAL topic: a dead letter must never sit in a
// FIFO group, since blocking that group is exactly what the publisher avoids.
const TopicDeadLetter = "aim-dead-letter"

// DeadLetterEnvelope wraps the message a consumer dropped with enough context
// to triage the failure and replay the untouched payload to SourceTopic.
type DeadLetterEnvelope struct {
	tracing.TraceContextFields

	// SourceTopic and Group name the topic and consumer group the message was
	// received on.
	SourceTopic string `json:"source_topic"`
	Group       string `json:"group,omitempty"`
	// Key is the source message key (conversation id, user id...).
	Key string `json:"key,omitempty"`
	// Body is the untouched source payload.
	Body string `json:"body"`
	// Error is the failure that made the consumer give up.
	Error string `json:"error"`
	// FailedAt is when the consumer gave up, in unix milliseconds.
	FailedAt int64 `json:"failed_at"`
}
