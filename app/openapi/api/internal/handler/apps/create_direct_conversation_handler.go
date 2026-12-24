// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package apps

import (
	"net/http"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/logic/apps"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func CreateDirectConversationHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateDirectConversationRequest
		if err := httpx.Parse(r, &req); err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
			return
		}

		l := apps.NewCreateDirectConversationLogic(r.Context(), svcCtx)
		resp, err := l.CreateDirectConversation(&req)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
