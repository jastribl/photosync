package photos

import (
	"encoding/json"
	"fmt"
	"strings"
)

// AutocloseURI returns the Picker URI with /autoclose appended, so
// the Picker tab closes itself once picking is done. Idempotent:
// a URI already carrying /autoclose is returned unchanged, and an
// empty URI stays empty. Every picker URI handed to the frontend
// (start responses and state views alike) goes through here — a
// fallback "Open the Picker" link without /autoclose leaves the
// tab open after picking.
func AutocloseURI(uri string) string {
	if uri == "" || strings.HasSuffix(uri, "/autoclose") {
		return uri
	}
	return strings.TrimSuffix(uri, "/") + "/autoclose"
}

func (m *Client) NewPickerSession() (*PickerSession, error) {
	request := PickerSessionRequest{}
	resp := &PickerSession{}

	err := m.postJson("https://photospicker.googleapis.com/v1/sessions", &request, &resp)
	if err != nil {
		return nil, err
	}

	resp.PollingURI = fmt.Sprintf("https://photospicker.googleapis.com/v1/sessions/%s", resp.ID)
	return resp, err
}

func (m *Client) GetSessionInfo(sessionID string) (*PickerSession, error) {
	resp, err := m.get(fmt.Sprintf(
		"https://photospicker.googleapis.com/v1/sessions/%s",
		sessionID,
	))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	d := &PickerSession{}
	err = json.NewDecoder(resp.Body).Decode(d)

	return d, err
}
