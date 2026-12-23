package errorx

import (
	"errors"
	"fmt"
	"strconv"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Error codes for auth domain sentinel errors.
// These are defined here alongside the RPC-level codes to provide a single catalog.
const (
	CodeInvalidCredentials = 1001
	CodeUserNotFound       = 1002
	CodeUserExists         = 1003
	CodeTokenInvalid       = 1004
	CodeTokenExpired       = 1005
	CodeUserBanned         = 1006
)

const (
	codeErrorReason   = "AIM_CODE_ERROR"
	codeErrorMetadata = "aim.biz_code"
)

// Bot OpenAPI error codes. They follow the RPC range convention, so the HTTP
// status comes from the leading digits: 40010 is a 400, 40110-40112 are 401s
// and 40310 is a 403.
const (
	// CodeBotTokenInvalid — `Authorization: Bot <token>` missing/malformed/unknown.
	CodeBotTokenInvalid = 40110
	// CodeBotTokenRevoked — token is revoked or expired.
	CodeBotTokenRevoked = 40111
	// CodeBotDisabled — owner user_info.status indicates the bot identity is disabled.
	CodeBotDisabled = 40112
	// CodeBotScopeDenied — token does not carry the required scope (e.g. messages:send).
	CodeBotScopeDenied = 40310
	// CodeBotWebhookInvalid — webhook URL or events list failed validation.
	CodeBotWebhookInvalid = 40010
)

// Logic-service domain codes, kept in the shared catalog so the reserved
// sub-blocks are visible from every service. The bot block above owns 40010,
// 40110-40112 and 40310; conversation takes 40011, 40311-40312, 40315-40317,
// 40410 and 40910, friendship takes 40012, 40313-40314 and 40411, and the
// tag/search codes keep their 4002x/4003x/4032x blocks in the logic service
// package.
const (
	CodeConversationNotGroup  = 40011
	CodeConversationNotOwner  = 40311
	CodeConversationNotAdmin  = 40312
	CodeConversationNotMember = 40315
	// CodeConversationOwnerTarget — the request named the group owner as its target.
	CodeConversationOwnerTarget = 40316
	// CodeConversationOwnerMustTransfer — the owner cannot leave; ownership must move first.
	CodeConversationOwnerMustTransfer = 40317
	CodeConversationNotFound          = 40410
	CodeConversationExists            = 40910

	CodeFriendshipSelfAdd    = 40012
	CodeFriendshipBlocked    = 40313
	CodeFriendshipNotPending = 40314
	CodeFriendshipNotFound   = 40411
)

// RTC control-plane codes reserve the 4013x / 4033x / 4043x / 4093x blocks.
// Non-members and non-initiators are forbidden; missing calls are 404; an
// overlapping or non-active call is a conflict; upstream failures surface as
// CodeInternal after errorx sanitization.
const (
	CodeRTCWebhookInvalid       = 40130
	CodeRTCNotMember            = 40331
	CodeRTCParticipantForbidden = 40332
	CodeRTCOnlyInitiatorCanEnd  = 40333
	CodeRTCCallNotFound         = 40430
	CodeRTCParticipantNotFound  = 40431
	CodeRTCCallAlreadyActive    = 40930
	CodeRTCCallNotActive        = 40931
)

// RPC-level error code ranges (service-side).
// Category = code / 100 maps to HTTP status:
//
//	40xxx → 400, 401xx → 401, 403xx → 403, 404xx → 404,
//	409xx → 409, 429xx → 429, 50xxx → 500.
const (
	CodeBadInput  = 40000
	CodeAuth      = 40100
	CodeForbidden = 40300
	CodeNotFound  = 40400
	CodeConflict  = 40900
	CodeRateLimit = 42900
	CodeInternal  = 50000
)

var (
	ErrInvalidCredentials = NewCodeError(CodeInvalidCredentials, "invalid email or password")
	ErrUserNotFound       = NewCodeError(CodeUserNotFound, "user not found")
	ErrUserExists         = NewCodeError(CodeUserExists, "user already exists")
	ErrTokenInvalid       = NewCodeError(CodeTokenInvalid, "invalid token")
	ErrTokenExpired       = NewCodeError(CodeTokenExpired, "token expired")
	ErrUserBanned         = NewCodeError(CodeUserBanned, "user is banned")
)

// CodeError represents an error with a biz code and message.
// It implements GRPCStatus() so gRPC carries the proper status code
// when the error crosses a gRPC boundary.
type CodeError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *CodeError) Error() string {
	return e.Message
}

// GRPCStatus returns the gRPC status for this error.
// When a gRPC server handler returns a *CodeError, the gRPC framework
// calls this method to derive the wire status. The status code keeps gRPC
// semantics while ErrorInfo metadata preserves the exact AIM biz code across
// RPC boundaries.
func (e *CodeError) GRPCStatus() *status.Status {
	st := status.New(grpcCodeFromBizCode(e.Code), e.Message)
	withDetails, err := st.WithDetails(&errdetails.ErrorInfo{
		Reason: codeErrorReason,
		Metadata: map[string]string{
			codeErrorMetadata: strconv.Itoa(e.Code),
		},
	})
	if err != nil {
		return st
	}
	return withDetails
}

// NewCodeError creates a new CodeError.
func NewCodeError(code int, message string) *CodeError {
	return &CodeError{
		Code:    code,
		Message: message,
	}
}

// NewCodeErrorf creates a new CodeError with formatted message.
func NewCodeErrorf(code int, format string, args ...any) *CodeError {
	return &CodeError{
		Code:    code,
		Message: fmt.Sprintf(format, args...),
	}
}

// Is checks if the error matches the target by comparing biz codes.
func (e *CodeError) Is(target error) bool {
	if ce, ok := errors.AsType[*CodeError](target); ok {
		return e.Code == ce.Code
	}

	return false
}

// FromGRPCError extracts a CodeError from a gRPC error.
// It recovers the biz code from the gRPC status code and preserves the message.
// Returns nil if err is nil or not a gRPC status error.
//
// Infrastructure gRPC codes (Internal, Unavailable, DataLoss, Aborted,
// DeadlineExceeded, Unknown) are sanitized: their original message is replaced
// with "internal error" to prevent infrastructure details from leaking.
func FromGRPCError(err error) *CodeError {
	if err == nil {
		return nil
	}

	st, ok := status.FromError(err)
	if !ok {
		return nil
	}

	code := bizCodeFromGRPCCode(st.Code())
	if detailedCode, ok := exactBizCodeFromStatus(st); ok {
		code = detailedCode
	}

	msg := st.Message()
	if isInfraGRPCCode(st.Code()) {
		msg = "internal error"
	}

	return NewCodeError(code, msg)
}

// HasBizCode reports whether err carries AIM biz-code metadata, i.e. it was
// produced by a *CodeError on the other side of an RPC boundary rather than by
// an infrastructure failure.
func HasBizCode(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := unwrapCodeError(err); ok {
		return true
	}
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	_, ok = exactBizCodeFromStatus(st)
	return ok
}

// IsInfraError reports whether err is a gRPC status whose code describes an
// infrastructure condition (Internal, Unavailable, DeadlineExceeded, ...)
// rather than an application-level failure.
func IsInfraError(err error) bool {
	if err == nil {
		return false
	}
	st, ok := status.FromError(err)
	return ok && isInfraGRPCCode(st.Code())
}

// unwrapCodeError returns the *CodeError carried by err, following wrapped
// errors, so callers can distinguish deliberate biz failures from raw errors.
func unwrapCodeError(err error) (*CodeError, bool) {
	if codeErr, ok := errors.AsType[*CodeError](err); ok {
		return codeErr, true
	}
	return nil, false
}

func exactBizCodeFromStatus(st *status.Status) (int, bool) {
	for _, detail := range st.Details() {
		info, ok := detail.(*errdetails.ErrorInfo)
		if !ok || info.GetReason() != codeErrorReason {
			continue
		}

		raw := info.GetMetadata()[codeErrorMetadata]
		code, err := strconv.Atoi(raw)
		if err != nil {
			return 0, false
		}
		return code, true
	}

	return 0, false
}

// isInfraGRPCCode returns true for gRPC codes that describe infrastructure
// conditions rather than application-level errors.
func isInfraGRPCCode(c codes.Code) bool {
	switch c {
	case codes.Internal, codes.Unavailable, codes.DataLoss,
		codes.Aborted, codes.DeadlineExceeded, codes.Unknown:
		return true
	default:
		return false
	}
}

// grpcCodeFromBizCode maps a biz code to the closest gRPC status code.
func grpcCodeFromBizCode(code int) codes.Code {
	category := code / 100

	switch {
	case category == 400:
		return codes.InvalidArgument
	case category == 401:
		return codes.Unauthenticated
	case category == 403:
		return codes.PermissionDenied
	case category == 404:
		return codes.NotFound
	case category == 409:
		return codes.AlreadyExists
	case category == 429:
		return codes.ResourceExhausted
	case category >= 500:
		return codes.Internal
	}

	// Sentinel codes (1xxx) predate the category scheme; map each one onto the
	// gRPC code that matches its HTTP semantics (see httpStatusFromCode).
	switch code {
	case CodeUserNotFound:
		return codes.NotFound
	case CodeUserExists:
		return codes.AlreadyExists
	case CodeUserBanned:
		return codes.PermissionDenied
	case CodeInvalidCredentials, CodeTokenInvalid, CodeTokenExpired:
		return codes.Unauthenticated
	default:
		return codes.Unauthenticated
	}
}

// bizCodeFromGRPCCode maps a gRPC status code to a category-wide biz code
// (e.g. 40000, 40100). It is only the fallback: CodeError.GRPCStatus attaches
// the exact biz code as an ErrorInfo detail, which FromGRPCError prefers.
func bizCodeFromGRPCCode(c codes.Code) int {
	switch c {
	case codes.InvalidArgument:
		return 40000
	case codes.Unauthenticated:
		return 40100
	case codes.PermissionDenied:
		return 40300
	case codes.NotFound:
		return 40400
	case codes.AlreadyExists:
		return 40900
	case codes.ResourceExhausted:
		return 42900
	case codes.Internal:
		return 50000
	default:
		return 50000
	}
}
