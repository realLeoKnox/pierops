package models

import "time"

// AccessGrant deliberately has no wildcard node or action semantics.
type AccessGrant struct {
	UserUUID   string `json:"user_uuid" gorm:"type:varchar(36);primaryKey"`
	ClientUUID string `json:"client_uuid" gorm:"type:varchar(36);primaryKey"`
	Action     string `json:"action" gorm:"type:varchar(40);primaryKey"`
}

type OperationAudit struct {
	ID         uint64    `json:"id" gorm:"primaryKey;autoIncrement"`
	Actor      string    `json:"actor" gorm:"type:varchar(64);index"`
	Action     string    `json:"action" gorm:"type:varchar(80)"`
	ClientUUID string    `json:"client_uuid,omitempty" gorm:"type:varchar(36);index"`
	Outcome    string    `json:"outcome" gorm:"type:varchar(20)"`
	Reason     string    `json:"reason" gorm:"type:varchar(80)"`
	Details    string    `json:"details,omitempty" gorm:"type:text"`
	Time       time.Time `json:"time" gorm:"index"`
}

type TerminalRecording struct {
	ID         string     `json:"id" gorm:"type:varchar(64);primaryKey"`
	SessionID  string     `json:"session_id" gorm:"type:varchar(64);index"`
	Actor      string     `json:"actor" gorm:"type:varchar(64);index"`
	ClientUUID string     `json:"client_uuid" gorm:"type:varchar(36);index"`
	StartedAt  time.Time  `json:"started_at" gorm:"index"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	DurationMs int64      `json:"duration_ms"`
	Bytes      int64      `json:"bytes"`
	Truncated  bool       `json:"truncated"`
	Status     string     `json:"status" gorm:"type:varchar(20)"`
	FileName   string     `json:"-" gorm:"type:varchar(128)"`
}
