// Code scaffolded by goctl. Safe to edit.
// goctl 1.10.1

package runtime

import (
	"net/http"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/logic/runtime"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func DeleteRuntimeWebhookHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := runtime.NewDeleteRuntimeWebhookLogic(r.Context(), svcCtx)
		resp, err := l.DeleteRuntimeWebhook()
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
