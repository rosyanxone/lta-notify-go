package http

import (
	"fmt"
	"go-chat/internal/adapter/dto"
	"go-chat/internal/app"
	"go-chat/internal/domain"
	"go-chat/internal/shared/convert"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type NotificationHandler struct {
	service          *app.NotificationService
	authService      *app.AuthService
	userService      *app.UserService
	chatService      *app.ChatService
	broadcastService *app.BroadcastService
}

func NewNotificationHandler(
	rg *gin.RouterGroup,
	service *app.NotificationService,
	authService *app.AuthService,
	userService *app.UserService,
	chatService *app.ChatService,
	broadcastService *app.BroadcastService,
) {
	h := &NotificationHandler{service, authService, userService, chatService, broadcastService}

	web := rg.Group("/web")

	// Browser needs, before it can call PushManager.subscribe().
	web.GET("/vapid-public-key", h.VAPIDPublicKey)

	web.POST("/renew", renewalSession, AuthMiddleware(authService), h.Subscribe)
	web.Use(AuthMiddleware(authService))
	{
		web.POST("/subscribe", h.Subscribe)
		web.POST("/unsubscribe", h.Unsubscribe)
	}

	rg.Use(AuthMiddleware(authService))
	{
		rg.POST("/notify", h.Notify)
	}
}

func (h *NotificationHandler) VAPIDPublicKey(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "success",
		"message": "VAPID public key",
		"data": gin.H{
			"public_key": h.service.VAPIDPublicKey(),
		},
	})
}

const renewalCookie = "__Secure-chat-renewal"
const renewalPath = "/api/web/renew"

// The browser sends the cookie only on the renewal path. Other routes
// continue to require explicit Bearer authentication.
func setRenewalCookie(c *gin.Context, token string) {
	maxAge := 30 * 24 * 60 * 60
	if token == "" {
		maxAge = -1
	}
	http.SetCookie(c.Writer, &http.Cookie{Name: renewalCookie, Value: token, Path: renewalPath,
		MaxAge: maxAge, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

func renewalSession(c *gin.Context) {
	cookie, err := c.Request.Cookie(renewalCookie)
	if err != nil || cookie.Value == "" || c.GetHeader("X-Push-Renewal") != "1" ||
		c.ContentType() != "application/json" || (c.GetHeader("Sec-Fetch-Site") != "" && c.GetHeader("Sec-Fetch-Site") != "same-origin") {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"status": "failed", "message": "Invalid renewal session"})
		return
	}
	c.Request.Header.Set("Authorization", "Bearer "+cookie.Value)
	c.Set("renewingPush", true)
	c.Next()
}

func (h *NotificationHandler) Subscribe(c *gin.Context) {
	userData, exists := c.Get("currentUser")

	if !exists {
		c.JSON(http.StatusInternalServerError, gin.H{
			"status":  "failed",
			"message": "Gagal mengambil data user",
			"data":    nil,
		})
		return
	}

	user := userData.(*domain.User)

	var req dto.PushSubscriptionRequest

	err := c.ShouldBindJSON(&req)

	if err != nil {
		c.Error(err)

		c.JSON(http.StatusBadRequest, gin.H{
			"status":  "failed",
			"message": "Invalid payload format",
			"data":    nil,
		})
		return
	}

	renewing := c.GetBool("renewingPush")
	if renewing != (req.PreviousEndpoint != "") || !strings.HasPrefix(req.Endpoint, "https://") {
		c.JSON(http.StatusBadRequest, gin.H{"status": "failed", "message": "Invalid subscription endpoint"})
		return
	}
	err = h.service.UpdateUserSubscription(c.Request.Context(), user.ID, req)

	if err != nil {
		c.Error(err)

		c.JSON(http.StatusInternalServerError, gin.H{
			"status":  "failed",
			"message": "Failed to save subscription",
			"data":    nil,
		})
		return
	}

	if !renewing {
		setRenewalCookie(c, strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "))
	}
	log.Printf("push user=%d subscription_saved=true renewal=%t", user.ID, renewing)
	c.JSON(http.StatusCreated, gin.H{
		"status":  "success",
		"message": "Subscription saved successfully",
		"data":    nil,
	})
}

func (h *NotificationHandler) Unsubscribe(c *gin.Context) {
	var req struct {
		Endpoint string `json:"endpoint" binding:"required"`
	}

	err := c.ShouldBindJSON(&req)

	if err != nil {
		c.Error(err)

		c.JSON(http.StatusBadRequest, gin.H{
			"status":  "failed",
			"message": "Invalid payload format",
			"data":    nil,
		})
		return
	}

	user := c.MustGet("currentUser").(*domain.User)
	err = h.service.UserUnsubscribe(c, user.ID, req.Endpoint)

	if err != nil {
		c.Error(err)

		c.JSON(http.StatusInternalServerError, gin.H{
			"status":  "failed",
			"message": "Failed to do unsubscribe",
			"data":    nil,
		})
		return
	}

	setRenewalCookie(c, "")
	c.JSON(http.StatusCreated, gin.H{
		"status":  "success",
		"message": "Unsubscribe successfully done",
		"data":    nil,
	})
}

// Notify saves the message and reports provider acceptance separately.
func (h *NotificationHandler) Notify(c *gin.Context) {
	userSenderData, exists := c.Get("currentUser")

	if !exists {
		c.JSON(http.StatusInternalServerError, gin.H{
			"status":  "failed",
			"message": "Gagal mengambil data user",
			"data":    nil,
		})
		return
	}

	userSender := userSenderData.(*domain.User)

	var req dto.NotifyRequest

	err := c.ShouldBindJSON(&req)

	if err != nil {
		c.Error(err)

		c.JSON(http.StatusBadRequest, gin.H{
			"status":  "failed",
			"message": "Invalid payload format",
			"data":    nil,
		})
		return
	}

	userTarget, err := h.userService.GetUserByPhoneNumber(c.Request.Context(), req.PhoneNumber)

	if err != nil {
		c.Error(err)

		if err.Error() == "user not found" {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"status":  "failed",
				"message": "Nomor hp yang diberikan tidak terdaftar!",
				"data":    nil,
			})
			return
		}

		c.JSON(http.StatusInternalServerError, gin.H{
			"status":  "failed",
			"message": "Terjadi kesalahan",
			"data":    nil,
		})
		return
	}

	if userSender.ID == userTarget.ID {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"status":  "failed",
			"message": "Nomor hp yang diberikan identikal",
			"data": gin.H{
				"user_sender": userSender.PhoneNumber,
				"user_target": userTarget.PhoneNumber,
			},
		})
		return
	}

	chat, err := h.chatService.GetChat(c, userSender.ID, userTarget.ID)

	if err != nil {
		c.Error(err)

		c.JSON(http.StatusInternalServerError, gin.H{
			"status":  "failed",
			"message": "Failed to get chat data",
			"data": gin.H{
				"user_sender_id": userSender.ID,
				"user_target_id": userTarget.ID,
			},
		})
		return
	}

	cmd := dto.CreateMessageCommand{
		ChatID:     chat.ID,
		Message:    req.Message,
		Url:        req.Url,
		UniqueCode: req.Code,
	}

	err = h.chatService.CreateNewMessage(c.Request.Context(), cmd)

	if err != nil {
		c.Error(err)

		c.JSON(http.StatusInternalServerError, gin.H{
			"status":  "failed",
			"message": "Failed to create message",
			"data": gin.H{
				"error":   err.Error(),
				"chat_id": chat.ID,
				"message": req.Message,
			},
		})
		return
	}

	channel := fmt.Sprintf("message.%d", chat.ChatRoomID)

	err = h.broadcastService.Send(
		c.Request.Context(),
		channel,
		"message.created",
		map[string]interface{}{
			"user_id": userSender.ID,
			"message": req.Message,
		},
	)

	if err != nil {
		c.Error(err)
	}

	channelRoom := fmt.Sprintf("room.%d", userTarget.ID)

	err = h.broadcastService.Send(
		c.Request.Context(),
		channelRoom,
		"message.created",
		nil,
	)

	if err != nil {
		c.Error(err)

		// c.JSON(http.StatusInternalServerError, gin.H{
		// 	"status":  "failed",
		// 	"message": "WebSocket broadcast failed",
		// 	"data": gin.H{
		// 		"error":   err.Error(),
		// 		"channel": channel,
		// 		"chat_id": chat.ID,
		// 		"message": req.Message,
		// 	},
		// })
		// return
	}

	report := notifyChat(c, h.chatService, h.service, chat, userTarget.ID, userSender.Name, req.Message)
	userNik := convert.NullIfEmpty(userTarget.Employee.UniqueNumber)

	c.JSON(http.StatusOK, gin.H{
		"status":  "success",
		"message": "Message successfully sent",
		"push":    report,
		"data": gin.H{
			"chat_id": chat.ID,
			"message": req.Message,
			"target_user": dto.UserDataResponse{
				ID:          userTarget.ID,
				Name:        userTarget.Name,
				NIK:         userNik,
				Email:       userTarget.Email,
				PhoneNumber: userTarget.PhoneNumber,
				Role:        userTarget.Roles[0].Name,
			},
		},
	})
}

// Saving the chat and submitting a push have independent outcomes. Both
// endpoints call this only after the message has been committed.
func notifyChat(c *gin.Context, chats *app.ChatService, pushes *app.NotificationService, chat *domain.Chat, targetID uint, title, body string) app.PushReport {
	url, err := chats.GetRoomChatUrl(c, chat.ID, chat.ChatRoomID)
	if err != nil {
		log.Printf("push user=%d chat=%d unread_lookup_failed=true", targetID, chat.ID)
		fallback := fmt.Sprintf("/chats/%d", chat.ChatRoomID)
		url = &fallback
	}
	return pushes.SendToUser(c.Request.Context(), targetID, dto.PushPayload{
		Title: title, Body: body,
		Actions: []dto.PushAction{{Title: "Buka", Action: "open_url"}},
		Data:    dto.PushData{URL: *url},
	})
}
