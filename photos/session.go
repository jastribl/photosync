package photos

import (
	"encoding/json"
	"fmt"
)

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
