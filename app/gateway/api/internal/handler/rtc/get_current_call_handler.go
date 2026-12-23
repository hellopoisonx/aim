// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package rtc

import (
	"net/http"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/logic/rtc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func GetCurrentCallHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.GetCurrentCallRequest
		if err := httpx.Parse(r, &req); err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
			return
		}

		l := rtc.NewGetCurrentCallLogic(r.Context(), svcCtx)
		resp, err := l.GetCurrentCall(&req)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
