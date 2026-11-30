package attach

import (
	"encoding/json"
	"errors"
)

// WireError is an error as it crosses an Attach: a Code a client maps back
// to the typed error it stands for, the message, and any Detail the typed
// error carries. A Code of "" is an error with no type to map back to.
type WireError struct {
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message"`
	Detail  json.RawMessage `json:"detail,omitempty"`
}

func (e *WireError) Error() string { return e.Message }

// Codes of this package's errors.
const (
	CodeVersion         = "version"
	CodeUnauthenticated = "unauthenticated"
	CodeNotGranted      = "not_granted"
	CodeRevoked         = "revoked"
	CodeHostStopped     = "host_stopped"
	CodeNotOverAttach   = "not_over_attach"
)

var sentinels = map[string]error{
	CodeUnauthenticated: ErrUnauthenticated,
	CodeNotGranted:      ErrNotGranted,
	CodeRevoked:         ErrRevoked,
	CodeHostStopped:     ErrHostStopped,
	CodeNotOverAttach:   ErrNotOverAttach,
}

// EncodeError is this package's errors on the wire, under their codes;
// any other error goes with no code. internal/node codes its own errors
// before falling back to this.
func EncodeError(err error) *WireError {
	var v *VersionError
	if errors.As(err, &v) {
		detail, _ := json.Marshal(versionDetail{Host: v.Host, Attacher: v.Attacher})
		return &WireError{Code: CodeVersion, Message: err.Error(), Detail: detail}
	}
	for code, s := range sentinels {
		if errors.Is(err, s) {
			return &WireError{Code: code, Message: err.Error()}
		}
	}
	return &WireError{Message: err.Error()}
}

// versionDetail is a VersionError's Detail.
type versionDetail struct {
	Host     int `json:"host"`
	Attacher int `json:"attacher"`
}

// Err is e as this package's own typed error when its Code is one of this
// package's, else e itself.
func (e *WireError) Err() error {
	if e.Code == CodeVersion {
		var d versionDetail
		if json.Unmarshal(e.Detail, &d) == nil {
			return &VersionError{Host: d.Host, Attacher: d.Attacher}
		}
	}
	if s, ok := sentinels[e.Code]; ok {
		return s
	}
	return e
}
