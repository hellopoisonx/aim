// Package httperr serializes OpenAPI v2 responses and errors with the shared
// AIM JSON envelope.
package httperr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/rest/httpx"
	"google.golang.org/grpc/status"
)

const (
	CodeOK       = 0
	CodeBadInput = 40000
	CodeInternal = 50000
)

type Envelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Body any    `json:"body"`
}

func Register() {
	httpx.SetOkHandler(OkResponse)
	httpx.SetErrorHandlerCtx(ErrorResponse)
}

func OkResponse(_ context.Context, v any) any {
	return Envelope{Code: CodeOK, Msg: "ok", Body: v}
}

func ErrorResponse(ctx context.Context, err error) (int, any) {
	statusCode, envelope := Classify(err)
	if statusCode >= http.StatusInternalServerError {
		logc.Errorf(ctx, "openapi request failed: %v", err)
	}
	return statusCode, envelope
}

func Classify(err error) (int, Envelope) {
	if codeErr, ok := errors.AsType[*errorx.CodeError](err); ok {
		return statusFromCode(codeErr.Code), Envelope{Code: codeErr.Code, Msg: codeErr.Message}
	}
	if _, ok := status.FromError(err); ok {
		if codeErr := errorx.FromGRPCError(err); codeErr != nil {
			return statusFromCode(codeErr.Code), Envelope{Code: codeErr.Code, Msg: codeErr.Message}
		}
	}
	return http.StatusBadRequest, Envelope{Code: CodeBadInput, Msg: err.Error()}
}

func Write(w http.ResponseWriter, err error) {
	statusCode, envelope := Classify(err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	if encodeErr := json.NewEncoder(w).Encode(envelope); encodeErr != nil {
		logc.Errorf(context.Background(), "openapi: write error envelope failed: %v", encodeErr)
	}
}

func statusFromCode(code int) int {
	if code >= 40000 && code <= 59999 {
		status := code / 100
		if status < http.StatusBadRequest {
			return http.StatusBadRequest
		}
		if status > http.StatusNetworkAuthenticationRequired {
			return http.StatusInternalServerError
		}
		return status
	}
	switch code {
	case errorx.CodeInvalidCredentials, errorx.CodeTokenInvalid, errorx.CodeTokenExpired:
		return http.StatusUnauthorized
	case errorx.CodeUserNotFound:
		return http.StatusNotFound
	case errorx.CodeUserExists:
		return http.StatusConflict
	case errorx.CodeUserBanned:
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}
