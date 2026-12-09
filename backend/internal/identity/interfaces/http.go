package interfaces

import (
	"net/http"

	"demolark/internal/identity/application"
	"demolark/internal/identity/domain"
	"demolark/internal/platform/httpapi"

	"github.com/gin-gonic/gin"
)

type handler struct{ service *application.Service }

func RegisterRoutes(public, secured *gin.RouterGroup, service *application.Service) {
	h := handler{service: service}
	public.POST("/auth/register", h.register)
	public.POST("/auth/login", h.login)
	public.POST("/auth/refresh", h.refresh)
	secured.POST("/auth/logout", h.logout)
	secured.POST("/auth/ws-ticket", h.ticket)
	secured.GET("/users/me", h.me)
	secured.GET("/users", h.search)
}

type profileResponse struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url"`
}

func profile(p domain.Profile) profileResponse {
	return profileResponse{ID: p.ID, Username: p.Username, Email: p.Email, DisplayName: p.DisplayName, AvatarURL: p.AvatarURL}
}

type tokensResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

type authResponse struct {
	User profileResponse `json:"user"`
	tokensResponse
}

func (h handler) register(c *gin.Context) {
	var input struct {
		Username    string `json:"username"`
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
	}
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	result, err := h.service.Register(c.Request.Context(), application.RegisterInput{
		Username: input.Username, Email: input.Email, DisplayName: input.DisplayName, Password: input.Password,
	})
	writeAuth(c, http.StatusCreated, result, err)
}

func (h handler) login(c *gin.Context) {
	var input struct {
		Account    string `json:"account"`
		Password   string `json:"password"`
		DeviceInfo string `json:"device_info"`
	}
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	result, err := h.service.Login(c.Request.Context(), application.LoginInput{
		Account: input.Account, Password: input.Password, DeviceInfo: input.DeviceInfo,
	})
	writeAuth(c, http.StatusOK, result, err)
}

func writeAuth(c *gin.Context, status int, result application.AuthResult, err error) {
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, status, authResponse{
		User: profile(result.User), tokensResponse: tokensResponse{result.AccessToken, result.RefreshToken},
	})
}

type refreshRequest struct {
	Token string `json:"refresh_token"`
}

func (h handler) refresh(c *gin.Context) {
	var input refreshRequest
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	pair, err := h.service.Refresh(c.Request.Context(), input.Token)
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusOK, tokensResponse{pair.AccessToken, pair.RefreshToken})
}

func (h handler) logout(c *gin.Context) {
	var input refreshRequest
	if !httpapi.DecodeJSON(c, &input) {
		return
	}
	if err := h.service.Logout(c.Request.Context(), httpapi.UserID(c), input.Token); err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusOK, gin.H{})
}

func (h handler) ticket(c *gin.Context) {
	ticket, ttl, err := h.service.IssueTicket(c.Request.Context(), httpapi.UserID(c))
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusOK, gin.H{"ticket": ticket, "expires_in": ttl})
}

func (h handler) me(c *gin.Context) {
	user, err := h.service.GetProfile(c.Request.Context(), httpapi.UserID(c))
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	httpapi.OK(c, http.StatusOK, profile(user))
}

func (h handler) search(c *gin.Context) {
	users, err := h.service.SearchUsers(c.Request.Context(), c.Query("q"))
	if err != nil {
		httpapi.Fail(c, err)
		return
	}
	items := make([]profileResponse, 0, len(users))
	for _, user := range users {
		items = append(items, profile(user))
	}
	httpapi.OK(c, http.StatusOK, gin.H{"items": items})
}
