package collector

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"synology-hyperbackup-exporter/internal/synology"
)

type collectedTask struct {
	name      string
	values    taskValues
	hasStatus bool
	collected bool
}

// A snapshot and its task map are immutable once published.
type snapshot struct {
	tasks       map[string]collectedTask
	listOK      bool
	up          bool
	lastSuccess time.Time
	duration    time.Duration
	polls       uint64
	failures    uint64
}

type Collector struct {
	dsm      *synology.Client
	location *time.Location
	interval time.Duration
	budget   time.Duration
	logger   *slog.Logger
	current  atomic.Pointer[snapshot]
}

func New(dsm *synology.Client, location *time.Location, interval, httpTimeout time.Duration, logger *slog.Logger) *Collector {
	c := &Collector{
		dsm: dsm, location: location, interval: interval,
		budget: max(interval, httpTimeout), logger: logger,
	}
	c.current.Store(&snapshot{})
	return c
}

func (c *Collector) Ready() bool {
	last := c.current.Load().lastSuccess
	return !last.IsZero() && time.Since(last)/3 < c.budget
}

// Run polls immediately, then waits between cycles until canceled.
func (c *Collector) Run(ctx context.Context) {
	for ctx.Err() == nil {
		pollCtx, cancel := context.WithTimeout(ctx, c.budget)
		c.poll(pollCtx)
		cancel()

		timer := time.NewTimer(c.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (c *Collector) poll(ctx context.Context) {
	start := time.Now()
	next := *c.current.Load()
	next.polls++

	tasks, err := c.dsm.List(ctx)
	next.listOK = err == nil
	next.up = false
	if err != nil {
		c.logger.Warn("DSM task list collection failed", "error", err)
	} else {
		previous := next.tasks
		next.tasks = make(map[string]collectedTask, len(tasks))
		var failures int
		var firstError, stopError error
		for _, task := range tasks {
			var status synology.Fields
			err := stopError
			if err == nil {
				status, err = c.dsm.Status(ctx, task.ID)
			}
			current := collectedTask{name: task.Name, collected: err == nil}
			if err == nil {
				current.hasStatus = true
				current.values = parseTask(status, task.Fields, c.location)
			} else {
				failures++
				if firstError == nil {
					firstError = err
				}
				if ctx.Err() != nil || errors.Is(err, synology.ErrLoginCooldown) {
					stopError = err
				}
				prior := previous[task.ID]
				current.hasStatus = prior.hasStatus
				if prior.hasStatus {
					current.values = prior.values
				} else {
					current.values = parseTask(nil, task.Fields, c.location)
				}
			}
			next.tasks[task.ID] = current
		}
		next.up = failures == 0
		if failures != 0 {
			c.logger.Warn("DSM task status collection incomplete", "failed_tasks", failures, "tasks", len(tasks), "first_error", firstError)
		}
	}

	finished := time.Now()
	next.duration = finished.Sub(start)
	if next.up {
		if next.lastSuccess.IsZero() {
			c.logger.Info("Initial DSM collection succeeded", "tasks", len(next.tasks))
		}
		next.lastSuccess = finished
	} else {
		next.failures++
	}
	c.current.Store(&next)
	c.logger.Debug("DSM collection finished", "up", next.up, "duration_seconds", next.duration.Seconds())
}
