package app

import (
	"context"
	"encoding/json"
	"errors"
	"go-chat/internal/adapter/dto"
	"go-chat/internal/port"
	"log"
	"net/http"
	"time"

	"github.com/SherClockHolmes/webpush-go"
)

type NotificationService struct {
	repo            port.NotificationRepository
	vapidPublicKey  string
	vapidPrivateKey string
	vapidSubject    string
	client          webpush.HTTPClient
}

func NewNotificationService(r port.NotificationRepository, vapidPublicKey, vapidPrivateKey, vapidSubject string) *NotificationService {
	return &NotificationService{
		r,
		vapidPublicKey,
		vapidPrivateKey,
		vapidSubject,
		&http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (s *NotificationService) UpdateUserSubscription(ctx context.Context, userID uint, req dto.PushSubscriptionRequest) error {
	return s.repo.UpdateUserSubscription(ctx, userID, req)
}

func (s *NotificationService) UserUnsubscribe(ctx context.Context, userID uint, endpoint string) error {
	return s.repo.UserUnsubscribe(ctx, userID, endpoint)
}

// VAPIDPublicKey exposes the public key so frontend can pass it to
// PushManager.subscribe({ applicationServerKey: ... }).
func (s *NotificationService) VAPIDPublicKey() string {
	return s.vapidPublicKey
}

// Accepted means the push provider accepted the request. Only the device
// can confirm that a notification appeared on screen.
type PushReport struct {
	Status   string `json:"status"`
	Accepted int    `json:"accepted"`
	Failed   int    `json:"failed"`
	Expired  int    `json:"expired"`
}

func (s *NotificationService) SendToUser(ctx context.Context, userID uint, payload dto.PushPayload) (report PushReport) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	defer func() {
		log.Printf("push user=%d status=%s accepted=%d failed=%d expired=%d", userID, report.Status, report.Accepted, report.Failed, report.Expired)
	}()
	subs, err := s.repo.GetSubscriptionsByUser(ctx, userID)
	if err != nil {
		return PushReport{Status: "lookup_failed"}
	}
	if len(subs) == 0 {
		return PushReport{Status: "no_subscription"}
	}

	message, err := json.Marshal(payload)
	if err != nil {
		return PushReport{Status: "payload_failed", Failed: len(subs)}
	}
	// Keep long messages in the chat. Send a short preview within the Web Push limit.
	if len(message) > 3900 {
		payload.Body = "Pesan baru. Buka aplikasi untuk membaca."
		message, err = json.Marshal(payload)
		if err != nil {
			return PushReport{Status: "payload_failed", Failed: len(subs)}
		}
	}

	for _, sub := range subs {
		resp, err := webpush.SendNotificationWithContext(ctx, message, &webpush.Subscription{
			Endpoint: sub.Endpoint,
			Keys:     webpush.Keys{P256dh: sub.PublicKey, Auth: sub.AuthToken},
		}, &webpush.Options{
			HTTPClient: s.client, Subscriber: s.vapidSubject, VAPIDPublicKey: s.vapidPublicKey,
			VAPIDPrivateKey: s.vapidPrivateKey, TTL: 86400, Urgency: "high",
		})
		if err != nil {
			report.Failed++
			// A transport error can contain the private endpoint URL.
			reason := "send_error"
			if errors.Is(err, context.DeadlineExceeded) {
				reason = "timeout"
			} else if errors.Is(err, context.Canceled) {
				reason = "canceled"
			} else if errors.Is(err, webpush.ErrMaxPadExceeded) {
				reason = "payload_too_large"
			}
			log.Printf("push user=%d subscription=%d reason=%s error_type=%T", userID, sub.ID, reason, err)
			continue
		}
		resp.Body.Close()
		log.Printf("push user=%d subscription=%d http_status=%d", userID, sub.ID, resp.StatusCode)
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			report.Accepted++
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
			report.Expired++
			if err := s.repo.RemoveExpired(ctx, userID, sub.ID); err != nil {
				log.Printf("push user=%d subscription=%d cleanup_failed", userID, sub.ID)
			}
		default:
			report.Failed++
		}
	}
	switch {
	case report.Accepted == len(subs):
		report.Status = "accepted"
	case report.Accepted > 0:
		report.Status = "partial"
	case report.Expired == len(subs):
		report.Status = "expired"
	default:
		report.Status = "failed"
	}
	return report
}
