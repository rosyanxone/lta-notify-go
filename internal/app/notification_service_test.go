package app

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/SherClockHolmes/webpush-go"
	"go-chat/internal/adapter/dto"
	"go-chat/internal/domain"
	"go-chat/internal/port"
)

type pushRepo struct {
	port.NotificationRepository
	rows      []domain.PushSubscription
	removed   []uint
	lookupErr error
}

func (r *pushRepo) GetSubscriptionsByUser(context.Context, uint) ([]domain.PushSubscription, error) {
	return r.rows, r.lookupErr
}
func (r *pushRepo) RemoveExpired(_ context.Context, userID, id uint) error {
	r.removed = append(r.removed, id)
	return nil
}

type testClient func(*http.Request) (*http.Response, error)

func (f testClient) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestPushOutcomes(t *testing.T) {
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		responses []int
		want      PushReport
	}{
		{"no subscription", nil, PushReport{Status: "no_subscription"}},
		{"lookup failure", nil, PushReport{Status: "lookup_failed"}},
		{"accepted", []int{201}, PushReport{Status: "accepted", Accepted: 1}},
		{"timeout", []int{0}, PushReport{Status: "failed", Failed: 1}},
		{"invalid key", []int{-1}, PushReport{Status: "failed", Failed: 1}},
		{"oversized", []int{201}, PushReport{Status: "accepted", Accepted: 1}},
		{"expired", []int{404, 410}, PushReport{Status: "expired", Expired: 2}},
		{"rejected", []int{403, 429, 503}, PushReport{Status: "failed", Failed: 3}},
		{"mixed", []int{0, 410, 201}, PushReport{Status: "partial", Failed: 1, Expired: 1, Accepted: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &pushRepo{}
			if tc.name == "lookup failure" {
				repo.lookupErr = errors.New("offline")
			}
			for i, status := range tc.responses {
				row := domain.PushSubscription{ID: uint(i + 1), Endpoint: "https://example.invalid/push", PublicKey: key, AuthToken: base64.StdEncoding.EncodeToString(make([]byte, 16))}
				if status == -1 {
					row.PublicKey = "!"
				}
				repo.rows = append(repo.rows, row)
			}
			service := NewNotificationService(repo, pub, priv, "test@example.invalid")
			calls := 0
			service.client = testClient(func(req *http.Request) (*http.Response, error) {
				if _, ok := req.Context().Deadline(); !ok {
					t.Fatal("missing deadline")
				}
				status := tc.responses[calls]
				calls++
				if status == 0 {
					return nil, context.DeadlineExceeded
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}, nil
			})
			payload := dto.PushPayload{Title: "Sender", Body: "Hello"}
			if tc.name == "oversized" {
				payload.Body = strings.Repeat("x", 4500)
			}
			got := service.SendToUser(context.Background(), 42, payload)
			if got != tc.want || len(repo.removed) != tc.want.Expired {
				t.Fatalf("got %+v removed %v, want %+v", got, repo.removed, tc.want)
			}
			for _, id := range repo.removed {
				if code := tc.responses[id-1]; code != 404 && code != 410 {
					t.Fatal("removed a live endpoint")
				}
			}
		})
	}
}
