// Package wshandler implements the gateway WebSocket endpoint: upgrade, the
// per-connection read loop and frame dispatch.
package wshandler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/hellopoisonx/aim/app/gateway/api/internal/authctx"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/config"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/httperr"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/svc"
	"github.com/hellopoisonx/aim/app/gateway/api/internal/ws"
	wsauth "github.com/hellopoisonx/aim/app/gateway/api/internal/ws/auth"
	sharedtracing "github.com/hellopoisonx/aim/app/shared/tracing"

	"github.com/coder/websocket"
	"github.com/zeromicro/go-zero/core/logc"
)

// WsHandler handles WebSocket upgrade requests at GET /ws.
type WsHandler struct {
	srv      *svc.ServiceContext
	manager  *ws.Manager
	frameSeq atomic.Int64 // server-side sequence counter
}

// NewWsHandler wires the endpoint to the service context and connection manager.
func NewWsHandler(srv *svc.ServiceContext, manager *ws.Manager) *WsHandler {
	return &WsHandler{
		srv:     srv,
		manager: manager,
	}
}

// frameBatchConf returns the coalescing limits for a connection that
// negotiated the aim.batch subprotocol, or a disabled conf for every other
// client: those drop envelopes as unknown frame types, so they must never
// receive one.
func frameBatchConf(ctx context.Context, negotiated string, conf config.WebSocketFrameBatch, identity authctx.Identity) ws.FrameBatchConf {
	if negotiated != ws.SubprotocolFrameBatch || !conf.Enabled {
		return ws.FrameBatchConf{}
	}

	logc.Infof(ctx, "ws frame batching negotiated: user_id=%d device_id=%s max_frames=%d max_bytes=%d",
		identity.UserID, identity.DeviceID, conf.MaxFrames, conf.MaxBytes)

	return ws.FrameBatchConf{MaxFrames: conf.MaxFrames, MaxBytes: conf.MaxBytes}
}

// ServeWS upgrades the HTTP connection to WebSocket and handles the session.
func (h *WsHandler) ServeWS(w http.ResponseWriter, r *http.Request) {
	authHeader := r.Header.Get("Authorization")

	claims, err := wsauth.ExtractAndValidate(authHeader, h.srv.Config.Auth.AccessSecret)
	if err != nil {
		// Write JSON error response before upgrade.
		httperr.Write(w, err)
		return
	}

	ctx := r.Context()

	// Configure WebSocket options
	opts := websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
		OriginPatterns:  h.srv.Config.WebSocket.OriginPatterns,
	}
	// Offer aim.batch so a client that unwraps FRAME_TYPE_FRAME_BATCH envelopes
	// can say so; Accept echoes it back only when the client offered it too.
	if h.srv.Config.WebSocket.FrameBatch.Enabled {
		opts.Subprotocols = []string{ws.SubprotocolFrameBatch}
	}

	conn, err := websocket.Accept(w, r, &opts)
	if err != nil {
		logc.Errorf(ctx, "ws upgrade failed: %v", err)
		return
	}

	conn.SetReadLimit(h.srv.Config.WebSocket.MaxMsgSize)

	// Detach it from the short-lived HTTP upgrade span: the WebSocket connection
	// can stay open for a long time, while per-frame spans and downstream RPC/broker
	// spans complete quickly. Keeping the upgrade span as their parent can make
	// tracing backends see children whose parent span has not been exported yet.
	ctx, cancel := context.WithCancel(sharedtracing.DetachSpanContext(r.Context()))
	defer cancel()

	identity := authctx.Identity{
		UserID:   claims.UserID,
		DeviceID: claims.DeviceID,
	}

	// Inject identity into context for downstream handlers
	ctx = authctx.WithIdentity(ctx, identity)

	presResult, err := h.manager.Register(ctx, identity, conn, cancel, ws.WithFrameBatching(frameBatchConf(ctx, conn.Subprotocol(), h.srv.Config.WebSocket.FrameBatch, identity)))
	if err != nil {
		logc.Errorf(ctx, "ws register failed: %v", err)

		_ = conn.Close(websocket.StatusInternalError, "registration failed")

		return
	}

	// Unregister is armed before any early return below.
	defer func() {
		// The connection context is already cancelled when the socket closes, so
		// cleanup gets a detached context; otherwise the Redis presence write and
		// the offline event would both fail with "context canceled".
		cleanupCtx := context.WithoutCancel(ctx)
		unregResult, err := h.manager.Unregister(cleanupCtx, identity)
		if err != nil {
			logc.Alert(cleanupCtx, fmt.Sprintf("ws unregister failed: %v", err))
		}

		// Publish presence event if user just went offline.
		if unregResult != nil && unregResult.Switched && h.srv.PresencePub != nil {
			if err := h.srv.PresencePub.PublishPresence(cleanupCtx, identity.UserID, unregResult.Status); err != nil {
				logc.Alert(cleanupCtx, fmt.Sprintf("failed to publish presence event on unregister: %v", err))
			}
		}
	}()

	if entry, err := h.manager.Get(identity); err == nil {
		ctx = withConnectionID(ctx, entry.ID)
	}

	if presResult != nil && presResult.Switched && h.srv.PresencePub != nil {
		if err := h.srv.PresencePub.PublishPresence(ctx, identity.UserID, presResult.Status); err != nil {
			logc.Alert(ctx, fmt.Sprintf("failed to publish presence event on register: %v", err))
		}
	}

	tokenExpiresAt := claims.ExpiresAt.Time
	if tokenExpiresAt.After(time.Now()) {
		h.manager.ArmTokenExpiry(identity, tokenExpiresAt.Unix(), time.Until(tokenExpiresAt), func() {
			h.sendTokenExpired(ctx, conn, identity, tokenExpiresAt.Unix())
		})
	} else {
		// Token already expired before connection - send expired frame and close
		h.sendTokenExpired(ctx, conn, identity, tokenExpiresAt.Unix())
		return
	}

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				// Normal disconnect via context cancellation
				logc.Infof(ctx, "ws connection closed by client")
			} else {
				// Check for WebSocket close
				closeErr := &websocket.CloseError{}
				if errors.As(err, &closeErr) {
					logc.Infof(ctx, "ws close: code=%d reason=%s", closeErr.Code, closeErr.Reason)
				} else {
					logc.Errorf(ctx, "ws read error: %v", err)
				}
			}

			return
		}

		// Handle the received frame
		if err := h.handleFrame(ctx, conn, data); err != nil {
			logc.Alert(ctx, fmt.Sprintf("handle frame error: %v", err))
		}
	}
}
