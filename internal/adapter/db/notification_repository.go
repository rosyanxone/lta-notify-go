package db

import (
	"context"
	"errors"
	"go-chat/internal/adapter/dto"
	"go-chat/internal/domain"
	"go-chat/internal/port"

	"gorm.io/gorm"
)

type NotificationRepository struct {
	db *gorm.DB
}

func NewNotificationRepository(db *gorm.DB) port.NotificationRepository {
	return &NotificationRepository{db: db}
}

func (r NotificationRepository) UpdateUserSubscription(ctx context.Context, userID uint, req dto.PushSubscriptionRequest) error {
	tx := r.db.WithContext(ctx).Begin()

	if tx.Error != nil {
		return tx.Error
	}

	// Automatically rollback if the function exits before committing
	defer tx.Rollback()

	// A renewal may only replace the previous endpoint owned by this account.
	if req.PreviousEndpoint != "" {
		result := tx.Where("subscribable_type = ? AND subscribable_id = ? AND endpoint = ?", "App\\Models\\User", userID, req.PreviousEndpoint).Delete(&domain.PushSubscription{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("subscription no longer current")
		}
	} else {
		// Explicit authenticated registration can reassign this browser after an account switch.
		if err := tx.Where("endpoint = ?", req.Endpoint).Delete(&domain.PushSubscription{}).Error; err != nil {
			return err
		}
	}
	newSub := domain.PushSubscription{
		SubscribableType: "App\\Models\\User",
		SubscribableID:   userID,
		Endpoint:         req.Endpoint,
		PublicKey:        req.Keys.P256dh,
		AuthToken:        req.Keys.Auth,
		ContentEncoding:  req.ContentEncoding,
	}

	err := tx.Create(&newSub).Error

	if err != nil {
		return err
	}

	return tx.Commit().Error
}

func (r NotificationRepository) GetSubscriptionsByUser(ctx context.Context, userID uint) ([]domain.PushSubscription, error) {
	var subs []domain.PushSubscription

	err := r.db.WithContext(ctx).
		Where("subscribable_type = ? AND subscribable_id = ?", "App\\Models\\User", userID).
		Find(&subs).
		Error

	if err != nil {
		return nil, err
	}

	return subs, nil
}

// A delayed 410 must never delete a newly registered row for the same endpoint.
func (r NotificationRepository) RemoveExpired(ctx context.Context, userID, id uint) error {
	return r.db.WithContext(ctx).Where("subscribable_type = ? AND subscribable_id = ? AND id = ?", "App\\Models\\User", userID, id).Delete(&domain.PushSubscription{}).Error
}

func (r NotificationRepository) UserUnsubscribe(ctx context.Context, userID uint, endpoint string) error {
	return r.db.WithContext(ctx).Where("subscribable_type = ? AND subscribable_id = ? AND endpoint = ?", "App\\Models\\User", userID, endpoint).Delete(&domain.PushSubscription{}).Error
}
