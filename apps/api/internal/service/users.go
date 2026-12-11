package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/period"
)

// UpdateMeInput is the PATCH /me body.
type UpdateMeInput struct {
	DisplayName          *string `json:"displayName"`
	Timezone             *string `json:"timezone"`
	Locale               *string `json:"locale"`
	PaydayDay            *int32  `json:"paydayDay"`
	DailyReminderEnabled *bool   `json:"dailyReminderEnabled"`
	DailyReminderHour    *int32  `json:"dailyReminderHour"`
	BillReminderDays     *int32  `json:"billReminderDays"`
	CashflowAlertEnabled *bool   `json:"cashflowAlertEnabled"`
	CompleteOnboarding   bool    `json:"completeOnboarding"`
}

// GetMe returns the profile row.
func (s *Service) GetMe(ctx context.Context, q *generated.Queries, userID uuid.UUID) (UserDTO, error) {
	user, err := q.GetUserByID(ctx, pgUUIDValue(userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return UserDTO{}, NotFound("User")
	}
	if err != nil {
		return UserDTO{}, mapDBError(err)
	}
	return userDTO(user), nil
}

// UpdateMe changes profile preferences.
func (s *Service) UpdateMe(ctx context.Context, q *generated.Queries, userID uuid.UUID, in UpdateMeInput) (UserDTO, error) {
	displayName := optionalString(in.DisplayName)
	if displayName == nil && in.DisplayName != nil {
		return UserDTO{}, Invalid("displayName", "Nama tampilan wajib diisi")
	}
	locale := optionalString(in.Locale)
	if locale != nil && *locale != "id-ID" && *locale != "en-US" {
		return UserDTO{}, Invalid("locale", "Locale harus id-ID atau en-US")
	}
	timezone := optionalString(in.Timezone)
	if timezone != nil {
		if _, err := time.LoadLocation(*timezone); err != nil {
			return UserDTO{}, Invalid("timezone", "Timezone tidak valid")
		}
	}
	var paydayDay *int16
	if in.PaydayDay != nil {
		if *in.PaydayDay < 1 || *in.PaydayDay > 28 {
			return UserDTO{}, Invalid("paydayDay", "Tanggal gajian harus antara 1 sampai 28")
		}
		v := int16(*in.PaydayDay)
		paydayDay = &v
	}
	var dailyReminderHour *int16
	if in.DailyReminderHour != nil {
		if *in.DailyReminderHour < 0 || *in.DailyReminderHour > 23 {
			return UserDTO{}, Invalid("dailyReminderHour", "Jam pengingat harian harus antara 0 sampai 23")
		}
		v := int16(*in.DailyReminderHour)
		dailyReminderHour = &v
	}
	var billReminderDays *int16
	if in.BillReminderDays != nil {
		if *in.BillReminderDays < 1 || *in.BillReminderDays > 14 {
			return UserDTO{}, Invalid("billReminderDays", "Jarak pengingat tagihan harus antara 1 sampai 14 hari")
		}
		v := int16(*in.BillReminderDays)
		billReminderDays = &v
	}

	user, err := q.UpdateUserPreferences(ctx, generated.UpdateUserPreferencesParams{
		DisplayName:          displayName,
		Timezone:             timezone,
		Locale:               locale,
		PaydayDay:            paydayDay,
		DailyReminderEnabled: in.DailyReminderEnabled,
		DailyReminderHour:    dailyReminderHour,
		BillReminderDays:     billReminderDays,
		CashflowAlertEnabled: in.CashflowAlertEnabled,
		ID:                   pgUUIDValue(userID),
	})
	if err != nil {
		return UserDTO{}, mapDBError(err)
	}
	if in.CompleteOnboarding {
		if err := q.MarkUserOnboarded(ctx, pgUUIDValue(userID)); err != nil {
			return UserDTO{}, mapDBError(err)
		}
		user.OnboardedAt.Valid = true
		user.OnboardedAt.Time = s.NowUTC()
	}
	return userDTO(user), nil
}

// UserPeriodPrefs loads the user's reporting timezone and monthly payday cycle start day.
func (s *Service) UserPeriodPrefs(ctx context.Context, q *generated.Queries, userID uuid.UUID) (*time.Location, int, error) {
	user, err := q.GetUserByID(ctx, pgUUIDValue(userID))
	if err != nil {
		return nil, 1, mapDBError(err)
	}
	tz := strings.TrimSpace(user.Timezone)
	if tz == "" {
		tz = "Asia/Jakarta"
	}
	return period.Location(tz), period.NormalizePayday(int(user.PaydayDay)), nil
}

// UserTimezone resolves the user's timezone, defaulting to Asia/Jakarta.
func (s *Service) UserTimezone(ctx context.Context, q *generated.Queries, userID uuid.UUID) (string, error) {
	user, err := q.GetUserByID(ctx, pgUUIDValue(userID))
	if err != nil {
		return "", mapDBError(err)
	}
	tz := strings.TrimSpace(user.Timezone)
	if tz == "" {
		tz = "Asia/Jakarta"
	}
	return tz, nil
}
