package synology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"
)

const (
	minLoginDelay = time.Minute
	maxLoginDelay = 15 * time.Minute
)

var ErrLoginCooldown = errors.New("DSM login is in cooldown")

func (c *Client) login(ctx context.Context) error {
	if time.Now().Before(c.nextLogin) {
		return ErrLoginCooldown
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A session parameter caused error 402 for the delegated DSM account.
	data, err := c.call(ctx, "SYNO.API.Auth", "login", "6", url.Values{
		"account": {c.username},
		"passwd":  {c.password},
		"format":  {"sid"},
	})
	var auth struct {
		SID string `json:"sid"`
	}
	if err == nil && (json.Unmarshal(data, &auth) != nil || auth.SID == "") {
		err = fmt.Errorf("login: missing or invalid session ID")
	}

	c.nextLogin = time.Now().Add(minLoginDelay)
	if err != nil {
		if c.loginDelay == 0 {
			c.loginDelay = minLoginDelay
		} else {
			c.loginDelay = min(c.loginDelay*2, maxLoginDelay)
		}
		c.nextLogin = time.Now().Add(c.loginDelay)
		return err
	}
	c.sid = auth.SID
	c.loginDelay = 0
	return nil
}

func (c *Client) Logout(ctx context.Context) error {
	defer c.http.CloseIdleConnections()
	if c.sid == "" {
		return nil
	}
	sid := c.sid
	c.sid = ""
	_, err := c.call(ctx, "SYNO.API.Auth", "logout", "6", url.Values{"_sid": {sid}})
	return err
}

func sessionExpired(err error) bool {
	var requestErr *requestError
	if !errors.As(err, &requestErr) {
		return false
	}
	// DSM common API errors for session timeout, duplicate login and missing SID.
	switch requestErr.dsmCode {
	case 106, 107, 119:
		return true
	default:
		return false
	}
}
