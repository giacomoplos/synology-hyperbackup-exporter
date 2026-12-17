package synology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Fields holds the task fields used by the exporter. Optional values are
// validated independently of the rest of the response.
type Fields map[string]json.RawMessage

type Task struct {
	ID     string
	Name   string
	Fields Fields
}

func (f Fields) String(key string) string {
	var value string
	_ = json.Unmarshal(f[key], &value)
	return value
}

func (c *Client) List(ctx context.Context) ([]Task, error) {
	data, err := c.readTask(ctx, "list", url.Values{
		"additional": {`["last_bkp_time","last_bkp_result"]`},
	})
	if err != nil {
		return nil, err
	}
	var list struct {
		Tasks []Fields `json:"task_list"`
	}
	if json.Unmarshal(data, &list) != nil || list.Tasks == nil {
		return nil, fmt.Errorf("list: missing or invalid task_list")
	}

	tasks := make([]Task, 0, len(list.Tasks))
	ids := make(map[string]bool, len(list.Tasks))
	for _, fields := range list.Tasks {
		id := taskID(fields["task_id"])
		if id == "" {
			id = taskID(fields["id"])
		}
		if id == "" || ids[id] {
			return nil, fmt.Errorf("list: missing, invalid or duplicate task ID")
		}
		ids[id] = true
		tasks = append(tasks, Task{ID: id, Name: fields.String("name"), Fields: fields})
	}
	return tasks, nil
}

func taskID(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	if _, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return string(raw)
	}
	return ""
}

func (c *Client) Status(ctx context.Context, id string) (Fields, error) {
	data, err := c.readTask(ctx, "status", url.Values{
		"task_id":    {id},
		"additional": {`["last_bkp_time","next_bkp_time","last_bkp_result","last_bkp_progress","last_bkp_success_version"]`},
	})
	if err != nil {
		return nil, err
	}
	var fields Fields
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, fmt.Errorf("status: missing or invalid task data")
	}
	return fields, nil
}

func (c *Client) readTask(ctx context.Context, method string, form url.Values) (json.RawMessage, error) {
	var retriedNetwork, renewedSession bool
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c.sid == "" {
			if err := c.login(ctx); err != nil {
				return nil, err
			}
		}
		form.Set("_sid", c.sid)
		data, err := c.call(ctx, "SYNO.Backup.Task", method, "1", form)
		if err == nil {
			return data, nil
		}
		if sessionExpired(err) {
			c.sid = ""
			if renewedSession {
				return nil, err
			}
			renewedSession = true
			continue
		}
		var requestErr *requestError
		if retriedNetwork || !errors.As(err, &requestErr) || !requestErr.retryable {
			return nil, err
		}
		retriedNetwork = true
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
