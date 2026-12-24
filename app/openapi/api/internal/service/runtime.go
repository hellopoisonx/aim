package service

import (
	"context"
	"errors"
	"strconv"
	"strings"

	attachmentpb "github.com/hellopoisonx/aim/app/attachment/rpc/pb"
	logicpb "github.com/hellopoisonx/aim/app/logic/rpc/pb"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/authz"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/identity"
	"github.com/hellopoisonx/aim/app/openapi/api/internal/types"
	"github.com/hellopoisonx/aim/app/openapi/api/model/dao"
	"github.com/hellopoisonx/aim/app/openapi/api/model/orm"
	sharedattachment "github.com/hellopoisonx/aim/app/shared/attachment"
	"github.com/hellopoisonx/aim/app/shared/errorx"
)

func (s *Service) GetMe(ctx context.Context) (*types.OpenAPIMeResponse, error) {
	app, id, _, err := s.authorizeRuntime(ctx, authz.ResourceApp, authz.ActionAppRead, 0)
	if err != nil {
		return nil, err
	}
	return &types.OpenAPIMeResponse{App: types.OpenAPIMe{
		AppId: strconv.FormatInt(app.AppID, 10), ShadowUserId: strconv.FormatInt(app.ShadowUserID, 10),
		Kind: app.Kind, Name: app.Name, Nickname: app.Nickname, Avatar: app.Avatar,
		Status: app.Status, Scopes: append([]string{}, id.Scopes...),
	}}, nil
}

func (s *Service) nativeBridge() logicpb.OpenAPIBridgeServiceClient {
	return s.bridge
}

func (s *Service) ListConversations(ctx context.Context) (*types.ListConversationsResponse, error) {
	app, id, _, err := s.authorizeRuntime(ctx, authz.ResourceConversation, authz.ActionConversationList, 0)
	if err != nil {
		return nil, err
	}
	bridge := s.nativeBridge()
	if bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	resp, rpcErr := bridge.ListExternalConversations(ctx, &logicpb.ListExternalConversationsReq{ShadowUserId: app.ShadowUserID})
	if rpcErr != nil {
		return nil, s.bridgeError(ctx, "openapi list conversations", rpcErr)
	}
	_ = id
	installs, err := s.store.ListLiveInstallations(ctx, app.AppID)
	if err != nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}
	active := make(map[int64]struct{}, len(installs))
	for _, inst := range installs {
		if inst.Status == orm.InstallationActive {
			active[inst.ConversationID] = struct{}{}
		}
	}
	out := make([]types.OpenAPIConversation, 0, len(resp.GetConversations()))
	for _, conv := range resp.GetConversations() {
		if _, ok := active[conv.GetId()]; !ok {
			continue
		}
		out = append(out, s.conversationView(conv))
	}
	return &types.ListConversationsResponse{Conversations: out}, nil
}

func (s *Service) GetConversationHistory(ctx context.Context, req *types.GetConversationHistoryRequest) (*types.GetConversationHistoryResponse, error) {
	convID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	app, _, inst, err := s.authorizeRuntime(ctx, authz.ResourceConversation, authz.ActionConversationHistory, convID)
	if err != nil {
		return nil, err
	}
	bridge := s.nativeBridge()
	if bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	cursorID, err := parseOptionalID(req.CursorId, "cursor_id")
	if err != nil {
		return nil, err
	}
	resp, rpcErr := bridge.GetExternalConversationHistory(ctx, &logicpb.GetExternalConversationHistoryReq{
		ShadowUserId: app.ShadowUserID, ConversationId: convID,
		CursorCreatedAt: req.CursorCreatedAt, CursorId: cursorID, Limit: req.Limit,
	})
	if rpcErr != nil {
		s.markMembershipDrift(ctx, inst, rpcErr)
		return nil, s.bridgeError(ctx, "openapi conversation history", rpcErr)
	}
	messages := make([]types.MessageItem, 0, len(resp.GetMessages()))
	for _, m := range resp.GetMessages() {
		messages = append(messages, s.messageView(m))
	}
	states := make([]types.ReadState, 0, len(resp.GetReadStates()))
	for _, st := range resp.GetReadStates() {
		states = append(states, s.readStateView(st))
	}
	nextID := ""
	if resp.GetNextCursorId() > 0 {
		nextID = strconv.FormatInt(resp.GetNextCursorId(), 10)
	}
	return &types.GetConversationHistoryResponse{
		Messages: messages, NextCursorCreatedAt: resp.GetNextCursorCreatedAt(),
		NextCursorId: nextID, HasMore: resp.GetHasMore(), ReadStates: states,
	}, nil
}

func (s *Service) GetConversationMessages(ctx context.Context, req *types.GetConversationMessagesRequest) (*types.GetConversationMessagesResponse, error) {
	convID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	app, _, inst, err := s.authorizeRuntime(ctx, authz.ResourceConversation, authz.ActionConversationHistory, convID)
	if err != nil {
		return nil, err
	}
	cursorID, err := parseOptionalID(req.CursorId, "cursor_id")
	if err != nil {
		return nil, err
	}
	direction := strings.ToLower(strings.TrimSpace(req.Direction))
	if direction == "" {
		direction = "backward"
	}
	if direction != "forward" && direction != "backward" {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "direction must be forward or backward")
	}
	bridge := s.nativeBridge()
	if bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	resp, rpcErr := bridge.GetExternalConversationMessages(ctx, &logicpb.GetExternalConversationMessagesReq{
		ShadowUserId: app.ShadowUserID, ConversationId: convID,
		Direction: direction, CursorId: cursorID, Limit: req.Limit,
	})
	if rpcErr != nil {
		s.markMembershipDrift(ctx, inst, rpcErr)
		return nil, s.bridgeError(ctx, "openapi conversation messages", rpcErr)
	}
	messages := make([]types.MessageItem, 0, len(resp.GetMessages()))
	for _, m := range resp.GetMessages() {
		messages = append(messages, s.messageView(m))
	}
	nextID := ""
	if resp.GetNextCursorId() > 0 {
		nextID = strconv.FormatInt(resp.GetNextCursorId(), 10)
	}
	return &types.GetConversationMessagesResponse{
		Messages: messages, NextCursorId: nextID, HasMore: resp.GetHasMore(),
	}, nil
}

func parseOptionalID(raw, field string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	return parseID(raw, field)
}

func (s *Service) GetConversationMembers(ctx context.Context, rawID string) (*types.GetConversationMembersResponse, error) {
	convID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	app, _, inst, err := s.authorizeRuntime(ctx, authz.ResourceConversation, authz.ActionConversationMembers, convID)
	if err != nil {
		return nil, err
	}
	bridge := s.nativeBridge()
	if bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	resp, rpcErr := bridge.GetExternalConversationMembers(ctx, &logicpb.GetExternalConversationMembersReq{
		ShadowUserId: app.ShadowUserID, ConversationId: convID,
	})
	if rpcErr != nil {
		s.markMembershipDrift(ctx, inst, rpcErr)
		return nil, s.bridgeError(ctx, "openapi conversation members", rpcErr)
	}
	out := make([]types.MemberDetail, 0, len(resp.GetMembers()))
	for _, m := range resp.GetMembers() {
		out = append(out, types.MemberDetail{
			UserId: strconv.FormatInt(m.GetUserId(), 10), Email: m.GetEmail(), Avatar: m.GetAvatar(),
			Role: m.GetRole(), JoinedAt: m.GetJoinedAt(), Name: m.GetName(),
		})
	}
	return &types.GetConversationMembersResponse{Members: out}, nil
}

func (s *Service) ListReadStates(ctx context.Context, rawID string) (*types.ListReadStatesResponse, error) {
	convID, err := parseID(rawID, "id")
	if err != nil {
		return nil, err
	}
	app, _, inst, err := s.authorizeRuntime(ctx, authz.ResourceConversation, authz.ActionReceiptRead, convID)
	if err != nil {
		return nil, err
	}
	bridge := s.nativeBridge()
	if bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	resp, rpcErr := bridge.ListExternalReadStates(ctx, &logicpb.ListExternalReadStatesReq{
		ShadowUserId: app.ShadowUserID, ConversationId: convID,
	})
	if rpcErr != nil {
		s.markMembershipDrift(ctx, inst, rpcErr)
		return nil, s.bridgeError(ctx, "openapi list read states", rpcErr)
	}
	out := make([]types.ReadState, 0, len(resp.GetReadStates()))
	for _, st := range resp.GetReadStates() {
		out = append(out, s.readStateView(st))
	}
	return &types.ListReadStatesResponse{ReadStates: out}, nil
}

func (s *Service) MarkRead(ctx context.Context, req *types.MarkReadRequest) (*types.MarkReadResponse, error) {
	convID, err := parseID(req.Id, "id")
	if err != nil {
		return nil, err
	}
	msgID, err := parseID(req.LastReadMessageId, "last_read_message_id")
	if err != nil {
		return nil, err
	}
	app, _, inst, err := s.authorizeRuntime(ctx, authz.ResourceConversation, authz.ActionReceiptWrite, convID)
	if err != nil {
		return nil, err
	}
	bridge := s.nativeBridge()
	if bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	resp, rpcErr := bridge.UpdateExternalReadReceipt(ctx, &logicpb.UpdateExternalReadReceiptReq{
		ShadowUserId: app.ShadowUserID, ConversationId: convID, LastReadMessageId: msgID,
	})
	if rpcErr != nil {
		s.markMembershipDrift(ctx, inst, rpcErr)
		return nil, s.bridgeError(ctx, "openapi update read receipt", rpcErr)
	}
	return &types.MarkReadResponse{ReadState: s.readStateView(resp.GetReadState())}, nil
}

func (s *Service) SendMessage(ctx context.Context, req *types.SendMessageRequest) (*types.SendMessageResponse, error) {
	convID, err := parseID(req.ConversationId, "conversation_id")
	if err != nil {
		return nil, err
	}
	app, _, inst, err := s.authorizeRuntime(ctx, authz.ResourceConversation, authz.ActionMessageSend, convID)
	if err != nil {
		return nil, err
	}
	bridge := s.nativeBridge()
	if bridge == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "openapi bridge is not configured")
	}
	resp, rpcErr := bridge.IngestExternalMessage(ctx, &logicpb.IngestExternalMessageReq{
		ShadowUserId: app.ShadowUserID, AppId: app.AppID, ConversationId: convID,
		MessageType: req.MessageType, Content: req.Content, ClientMsgId: req.ClientMsgId, Mentions: req.Mentions,
	})
	if rpcErr != nil {
		s.markMembershipDrift(ctx, inst, rpcErr)
		return nil, s.bridgeError(ctx, "openapi send message", rpcErr)
	}
	return &types.SendMessageResponse{
		MessageId: strconv.FormatInt(resp.GetMessageId(), 10), ClientMsgId: resp.GetClientMsgId(),
		AcceptedAt: resp.GetAcceptedAt(),
	}, nil
}

func (s *Service) runtimeApp(ctx context.Context) (orm.OpenAPIApp, identity.AppIdentity, error) {
	id, ok := identity.AppFromContext(ctx)
	if !ok {
		return orm.OpenAPIApp{}, id, errorx.NewCodeError(errorx.CodeOpenAPICredentialInvalid, "missing application identity")
	}
	app, err := s.store.GetApp(ctx, id.AppID)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			return orm.OpenAPIApp{}, id, errorx.NewCodeError(errorx.CodeOpenAPIAppDisabled, "application is not active")
		}
		return orm.OpenAPIApp{}, id, errorx.NewCodeError(errorx.CodeInternal, "internal error")
	}
	if app.Status != orm.AppStatusActive || app.ShadowUserID != id.ShadowUserID {
		return orm.OpenAPIApp{}, id, errorx.NewCodeError(errorx.CodeOpenAPIAppDisabled, "application is not active")
	}
	return app, id, nil
}

func (s *Service) DownloadAttachment(ctx context.Context, rawID string) (*types.DownloadAttachmentResponse, error) {
	app, _, err := s.runtimeApp(ctx)
	if err != nil {
		return nil, err
	}
	if s.attachment == nil {
		return nil, errorx.NewCodeError(errorx.CodeInternal, "attachment service is not configured")
	}
	fileID := rawID
	if fileID == "" {
		return nil, errorx.NewCodeError(errorx.CodeBadInput, "id is required")
	}
	fileInfo, rpcErr := s.attachment.GetFile(ctx, &attachmentpb.GetFileReq{UserId: app.ShadowUserID, FileId: fileID})
	if rpcErr != nil {
		return nil, errorx.SanitizeGRPCError(ctx, "openapi get attachment", rpcErr)
	}
	if fileInfo.GetStatus() != sharedattachment.UploadStatusUploaded {
		return nil, errorx.NewCodeError(errorx.CodeNotFound, "attachment not available")
	}
	convID := fileInfo.GetConversationId()
	if convID <= 0 {
		return nil, errorx.NewCodeError(errorx.CodeNotFound, "attachment has no associated conversation")
	}
	_, _, inst, err := s.authorizeRuntime(ctx, authz.ResourceConversation, authz.ActionAttachmentDownload, convID)
	if err != nil {
		return nil, err
	}
	_ = inst
	downloadResp, rpcErr := s.attachment.AuthorizeDownload(ctx, &attachmentpb.AuthorizeDownloadReq{
		UserId: app.ShadowUserID, FileId: fileID,
	})
	if rpcErr != nil {
		return nil, errorx.SanitizeGRPCError(ctx, "openapi authorize attachment download", rpcErr)
	}
	return &types.DownloadAttachmentResponse{
		Url: downloadResp.GetUrl(), Headers: downloadResp.GetHeaders(), ExpiresAt: downloadResp.GetExpiresAt(),
	}, nil
}
