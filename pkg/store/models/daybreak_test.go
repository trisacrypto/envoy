package models_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/store/mock"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"go.rtnl.ai/ulid"
)

func TestDaybreakSyncParams(t *testing.T) {
	fields := GetPublicFieldNames(models.DaybreakSync{})
	params := GetParamsNames(&models.DaybreakSync{}, nil)
	require.ElementsMatch(t, fields, params, "the model's public fields and Params() lists should have the same names")
}

func TestDaybreakSyncScan(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		data := []any{
			1,                       // id (ignored)
			time.Now(),              // Cursor
			time.Now(),              // Started
			time.Now(),              // Finished
			models.SyncResultFailed, // Result
			"daybreak is down",      // Error
			1,                       // Inserted
			2,                       // Updated
			3,                       // Deleted
			4,                       // Skipped
			time.Now(),              // Modified
		}
		mockScanner := &mock.MockScanner{}
		mockScanner.SetData(data)

		model := &models.DaybreakSync{}
		err := model.Scan(mockScanner)
		require.NoError(t, err, "expected no errors from the scanner")
		mockScanner.AssertScanned(t, len(data))

		require.Equal(t, data[1], model.Cursor.Time, "expected field Cursor to match data[1]")
		require.Equal(t, data[2], model.Started.Time, "expected field Started to match data[2]")
		require.Equal(t, data[3], model.Finished.Time, "expected field Finished to match data[3]")
		require.Equal(t, data[4], model.Result, "expected field Result to match data[4]")
		require.Equal(t, data[5], model.Error, "expected field Error to match data[5]")
		require.Equal(t, data[6], model.Inserted, "expected field Inserted to match data[6]")
		require.Equal(t, data[7], model.Updated, "expected field Updated to match data[7]")
		require.Equal(t, data[8], model.Deleted, "expected field Deleted to match data[8]")
		require.Equal(t, data[9], model.Skipped, "expected field Skipped to match data[9]")
		require.Equal(t, data[10], model.Modified, "expected field Modified to match data[10]")
	})

	t.Run("NoCursor", func(t *testing.T) {
		data := []any{1, nil, nil, nil, "", "", 0, 0, 0, 0, time.Now()}
		mockScanner := &mock.MockScanner{}
		mockScanner.SetData(data)

		model := &models.DaybreakSync{}
		err := model.Scan(mockScanner)
		require.NoError(t, err, "expected no errors from the scanner")
		require.False(t, model.Cursor.Valid, "expected no cursor before the first sync")
		require.False(t, model.Started.Valid, "expected no start time before the first sync")
	})
}

func TestDaybreakOverrideParams(t *testing.T) {
	fields := GetPublicFieldNames(models.DaybreakOverride{})
	params := GetParamsNames(&models.DaybreakOverride{}, nil)
	require.ElementsMatch(t, fields, params, "the model's public fields and Params() lists should have the same names")
}

func TestDaybreakOverrideScan(t *testing.T) {
	data := []any{
		uuid.NewString(),           // DaybreakID
		ulid.MakeSecure().String(), // CounterpartyID
		models.OverrideCloned,      // Reason
		time.Now(),                 // Created
		time.Now(),                 // Modified
	}
	mockScanner := &mock.MockScanner{}
	mockScanner.SetData(data)

	model := &models.DaybreakOverride{}
	err := model.Scan(mockScanner)
	require.NoError(t, err, "expected no errors from the scanner")
	mockScanner.AssertScanned(t, len(data))

	require.Equal(t, data[0], model.DaybreakID.String(), "expected field DaybreakID to match data[0]")
	require.Equal(t, data[1], model.CounterpartyID.String(), "expected field CounterpartyID to match data[1]")
	require.Equal(t, data[2], model.Reason, "expected field Reason to match data[2]")
	require.Equal(t, data[3], model.Created, "expected field Created to match data[3]")
	require.Equal(t, data[4], model.Modified, "expected field Modified to match data[4]")
}
