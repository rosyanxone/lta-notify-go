package http

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"go-chat/internal/adapter/dto"
	"go-chat/internal/app"
	"go-chat/internal/app/auth"
	"go-chat/internal/domain"
	"go-chat/internal/port"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type pushTestStore struct {
	port.AuthRepository
	port.UserRepository
	port.ChatRepository
	port.NotificationRepository
	owner    uint
	previous string
	saved    int
	saveErr  error
}

func (s *pushTestStore) GetUserByToken(_ context.Context, id, hash string) (*domain.User, error) {
	if id != "7" || hash != auth.HashToken("session") {
		return nil, errors.New("invalid")
	}
	return &domain.User{ID: 12}, nil
}
func (s *pushTestStore) UpdateLastUsedToken(context.Context, string) error { return nil }
func (s *pushTestStore) UpdateUserSubscription(_ context.Context, id uint, req dto.PushSubscriptionRequest) error {
	s.owner = id
	s.previous = req.PreviousEndpoint
	return nil
}
func (s *pushTestStore) GetSubscriptionsByUser(context.Context, uint) ([]domain.PushSubscription, error) {
	return nil, nil
}
func (s *pushTestStore) GetChat(context.Context, string, string) (*domain.Chat, error) {
	return &domain.Chat{ID: 21, ChatRoomID: 22}, nil
}
func (s *pushTestStore) GetTotalUnread(context.Context, string) (*uint64, error) {
	return new(uint64), nil
}
func (s *pushTestStore) FindByPhoneNumber(context.Context, string) (*domain.User, error) {
	return &domain.User{ID: 13}, nil
}
func (s *pushTestStore) CreateNewMessage(context.Context, *domain.ChatMessage) error {
	s.saved++
	return s.saveErr
}

func TestPushRenewal(t *testing.T) {
	store := &pushTestStore{}
	router := gin.New()
	NewNotificationHandler(router.Group("/api"), app.NewNotificationService(store, "", "", ""), app.NewAuthService(store), nil, nil, nil)
	post := func(path, body string, cookie *http.Cookie, header string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://example.invalid/api/web/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if path == "subscribe" {
			req.Header.Set("Authorization", "Bearer 7|session")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		req.Header.Set("X-Push-Renewal", header)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	sub := `{"user_id":99,"endpoint":"https://example.invalid/old","keys":{"p256dh":"abc","auth":"def"}}`
	renewal := `{"previous_endpoint":"https://example.invalid/old","endpoint":"https://example.invalid/new","keys":{"p256dh":"abc","auth":"def"}}`
	rec := post("subscribe", sub, nil, "")
	if rec.Code != 201 || store.owner != 12 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].Path != renewalPath || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("missing cookie restrictions")
	}
	if post("renew", renewal, nil, "1").Code != 401 || post("renew", renewal, cookies[0], "").Code != 401 {
		t.Fatal("missing authentication or renewal header accepted")
	}
	if post("renew", sub, cookies[0], "1").Code != 400 {
		t.Fatal("missing previous endpoint accepted")
	}
	if post("renew", renewal, cookies[0], "1").Code != 201 || store.previous != "https://example.invalid/old" || store.owner != 12 {
		t.Fatal("renewal failed")
	}
	cookies[0].Value = "7|expired"
	if post("renew", renewal, cookies[0], "1").Code != 401 {
		t.Fatal("invalid session accepted")
	}
}

func TestSaveBeforePush(t *testing.T) {
	store := &pushTestStore{}
	router := gin.New()
	NewChatHandler(router.Group("/api"), app.NewChatService(store), app.NewAuthService(store), app.NewUserService(store), app.NewNotificationService(store, "", "", ""))
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/chat/send", strings.NewReader(`{"phone_number":"1234","message":"hi","is_notify":true}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer 7|session")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := post(); rec.Code != 201 || store.saved != 1 || !strings.Contains(rec.Body.String(), "no_subscription") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	store.saveErr = errors.New("save failed")
	if rec := post(); rec.Code != 500 || strings.Contains(rec.Body.String(), "no_subscription") {
		t.Fatal(rec.Code, rec.Body.String())
	}
}
