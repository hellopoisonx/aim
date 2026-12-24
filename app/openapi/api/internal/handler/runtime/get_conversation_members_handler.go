// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package runtime

import (
	"net/http"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/logic/runtime"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func GetConversationMembersHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.GetConversationMembersRequest
		if err := httpx.Parse(r, &req); err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
			return
		}

		l := runtime.NewGetConversationMembersLogic(r.Context(), svcCtx)
		resp, err := l.GetConversationMembers(&req)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
