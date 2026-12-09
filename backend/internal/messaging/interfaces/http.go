package interfaces

import (
	"net/http"
	"strconv"
	"time"

	"demolark/internal/messaging/application"
	"demolark/internal/messaging/domain"
	"demolark/internal/messaging/wire"
	"demolark/internal/platform/httpapi"
	"demolark/internal/shared"

	"github.com/gin-gonic/gin"
)

type handler struct{ service *application.Service }

func RegisterRoutes(secured *gin.RouterGroup, service *application.Service) {
	h := handler{service: service}
	secured.GET("/conversations", h.conversations)
	secured.POST("/conversations/dm", h.createDM)
	secured.POST("/conversations/group", h.createGroup)
	secured.GET("/conversations/:id/members", h.members)
	secured.POST("/conversations/:id/members", h.invite)
	secured.GET("/conversations/:id/messages", h.messages)
	secured.POST("/conversations/:id/messages", h.send)
	secured.POST("/conversations/:id/read", h.read)
	secured.POST("/messages/:id/revoke", h.revoke)
}

type conversationResponse struct {
	ID             string             `json:"id"`
	Type           string             `json:"type"`
	Name           string             `json:"name"`
	AvatarURL      string             `json:"avatar_url"`
	LastSeq        int64              `json:"last_seq"`
	LastReadSeq    int64              `json:"last_read_seq"`
	UnreadCount    int64              `json:"unread_count"`
	LastMsgPreview string             `json:"last_msg_preview"`
	LastMessageAt  time.Time          `json:"last_message_at"`
	PeerUser       *wire.UserSnapshot `json:"peer_user,omitempty"`
}

func conversationDTO(c domain.ConversationSummary) conversationResponse {
	return conversationResponse{
		ID: c.ID, Type: c.Type, Name: c.Name, AvatarURL: c.AvatarURL,
		LastSeq: c.LastSeq, LastReadSeq: c.LastReadSeq, UnreadCount: c.UnreadCount,
		LastMsgPreview: c.LastMsgPreview, LastMessageAt: c.LastMessageAt.UTC(), PeerUser: wire.Snapshot(c.Peer),
	}
}

func (h handler) conversations(c *gin.Context) {
	conversations, err := h.service.ListConversations(c.Request.Context(), httpapi.UserID(c))
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	items := make([]conversationResponse, 0, len(conversations))
	for _, conversation := range conversations {
		items = append(items, conversationDTO(conversation))
	}
	httpapi.OK(c, http.StatusOK, gin.H{"items": items})
}

func (h handler) createDM(c *gin.Context) {
	var input struct {
		TargetUserID string `json:"target_user_id"`
	}
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	conversation, err := h.service.CreateDM(c.Request.Context(), httpapi.UserID(c), input.TargetUserID)
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusOK, gin.H{"conversation": conversationDTO(conversation)})
}

func (h handler) createGroup(c *gin.Context) {
	var input struct {
		Name      string   `json:"name"`
		MemberIDs []string `json:"member_ids"`
	}
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	conversation, err := h.service.CreateGroup(c.Request.Context(), httpapi.UserID(c), input.Name, input.MemberIDs)
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusCreated, gin.H{"conversation": conversationDTO(conversation)})
}

type memberResponse struct {
	UserID      string `json:"user_id"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url"`
	Role        string `json:"role"`
	Online      bool   `json:"online"`
}

func (h handler) members(c *gin.Context) {
	members, err := h.service.ListMembers(c.Request.Context(), httpapi.UserID(c), c.Param("id"))
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	items := make([]memberResponse, 0, len(members))
	for _, m := range members {
		items = append(items, memberResponse{
			UserID: m.UserID, DisplayName: m.Profile.DisplayName, AvatarURL: m.Profile.AvatarURL, Role: m.Role, Online: m.Online,
		})
	}
	httpapi.OK(c, http.StatusOK, gin.H{"items": items})
}

func (h handler) invite(c *gin.Context) {
	var input struct {
		UserIDs []string `json:"user_ids"`
	}
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	if err := h.service.InviteMembers(c.Request.Context(), httpapi.UserID(c), c.Param("id"), input.UserIDs); err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusOK, gin.H{})
}

func (h handler) messages(c *gin.Context) {
	values := c.Request.URL.Query()
	var page domain.PageQuery
	before, after := values.Has("before_seq"), values.Has("after_seq")
	if before {
		seq, err := strconv.ParseInt(values.Get("before_seq"), 10, 64)
		if err != nil {
			httpapi.Fail(c, shared.NewError(shared.InvalidArgument))
			return
		}
		page.Before = &seq
	}
	if after {
		seq, err := strconv.ParseInt(values.Get("after_seq"), 10, 64)
		if err != nil {
			httpapi.Fail(c, shared.NewError(shared.InvalidArgument))
			return
		}
		page.After = &seq
	}
	if values.Has("limit") {
		limit, err := strconv.Atoi(values.Get("limit"))
		if err != nil {
			httpapi.Fail(c, shared.NewError(shared.InvalidArgument))
			return
		}
		page.Limit = limit
	}
	messages, hasMore, err := h.service.ListMessages(c.Request.Context(), httpapi.UserID(c), c.Param("id"), page)
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	items := make([]wire.Message, 0, len(messages))
	for _, message := range messages {
		items = append(items, wire.MessageDTO(message))
	}
	httpapi.OK(c, http.StatusOK, gin.H{"items": items, "has_more": hasMore})
}

func (h handler) send(c *gin.Context) {
	var input wire.SendMessage
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	result, err := h.service.SendMessage(c.Request.Context(), httpapi.UserID(c), c.Param("id"), application.SendInput{
		ClientMsgID: input.ClientMsgID, MsgType: input.MsgType, Content: input.Content, ReplyToMsgID: input.ReplyToMsgID,
	})
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusCreated, gin.H{"message": wire.MessageDTO(result)})
}

func (h handler) read(c *gin.Context) {
	var input struct {
		Seq *int64 `json:"seq"`
	}
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	if input.Seq == nil {
		httpapi.Fail(c, shared.NewError(shared.InvalidArgument))
		return
	}
	if err := h.service.MarkRead(c.Request.Context(), httpapi.UserID(c), c.Param("id"), *input.Seq); err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusOK, gin.H{})
}

func (h handler) revoke(c *gin.Context) {
	message, err := h.service.RevokeMessage(c.Request.Context(), httpapi.UserID(c), c.Param("id"))
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusOK, gin.H{"message": wire.MessageDTO(message)})
}
