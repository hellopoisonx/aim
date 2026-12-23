// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package rtc

import (
	"io"
	"net/http"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/logic/rtc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/shared/errorx"
	"github.com/zeromicro/go-zero/rest/httpx"
)

const maxWebhookBodyBytes = 1 << 20

func HandleRTCWebhookHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Keep the exact raw bytes for LiveKit's SHA256 payload verification and
		// bound the unauthenticated webhook body before reading it.
		r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, errorx.NewCodeError(errorx.CodeRTCWebhookInvalid, "invalid livekit webhook"))
			return
		}

		l := rtc.NewHandleRTCWebhookLogic(r.Context(), svcCtx)
		resp, err := l.HandleRTCWebhook(rawBody, r.Header.Get("Authorization"))
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
