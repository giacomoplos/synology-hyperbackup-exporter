package collector

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"synology-hyperbackup-exporter/internal/synology"
)

const namespace = "synology_hyperbackup"

var taskLabels = []string{"task_id", "task_name"}
var statuses = [...]string{"done", "failed", "suspend", "none", "unknown"}

const (
	lastRun = iota
	lastEnd
)

func desc(name, help string, labels ...string) *prometheus.Desc {
	return prometheus.NewDesc(prometheus.BuildFQName(namespace, "", name), help, labels, nil)
}

var (
	taskInfo       = desc("task_info", "Hyper Backup task identity.", taskLabels...)
	taskStatus     = desc("task_status", "One-hot encoding of the last backup result.", "task_id", "task_name", "status")
	taskDuration   = desc("task_duration_seconds", "Approximate duration derived from DSM last backup start and end timestamps.", taskLabels...)
	taskError      = desc("task_error_code", "Raw DSM last backup error code, including codes returned for successful backups.", taskLabels...)
	taskProgress   = desc("task_progress_ratio", "Last progress reported by DSM as a ratio between 0 and 1.", taskLabels...)
	taskCollection = desc("task_collection_success", "Whether this task's status was collected in the latest poll.", taskLabels...)

	taskCount    = desc("tasks", "Number of tasks in the last authoritative DSM task list.")
	up           = desc("up", "Whether the latest DSM poll collected the task list and all task statuses successfully.")
	lastSuccess  = desc("last_successful_scrape_timestamp_seconds", "Unix timestamp of the last complete successful DSM poll.")
	scrapeTime   = desc("scrape_duration_seconds", "Duration of the latest DSM poll in seconds.")
	scrapeTotal  = desc("scrapes_total", "Total completed DSM polls.")
	scrapeErrors = desc("scrape_errors_total", "Total DSM polls with a list or task status collection failure.")
)

var timestampFields = [...]struct {
	key  string
	desc *prometheus.Desc
}{
	lastRun: {"last_bkp_time", desc("task_last_run_timestamp_seconds", "Unix timestamp of the last backup start reported by DSM.", taskLabels...)},
	lastEnd: {"last_bkp_end_time", desc("task_last_end_timestamp_seconds", "Unix timestamp of the last backup end reported by DSM.", taskLabels...)},
	{"last_bkp_success_time", desc("task_last_success_timestamp_seconds", "Unix timestamp of the last successful backup reported by DSM.", taskLabels...)},
	{"next_bkp_time", desc("task_next_run_timestamp_seconds", "Unix timestamp of the next backup scheduled by DSM.", taskLabels...)},
}

type taskValues struct {
	result     string
	timestamps [len(timestampFields)]time.Time
	errorCode  *int64
	progress   *float64
}

func parseTask(status, list synology.Fields, location *time.Location) taskValues {
	// The list request explicitly retrieves the result and start time.
	result := status.String("last_bkp_result")
	if status["last_bkp_result"] == nil {
		result = list.String("last_bkp_result")
	}
	values := taskValues{result: "unknown"}
	for _, known := range statuses {
		if result == known {
			values.result = known
			break
		}
	}

	for i, field := range timestampFields {
		raw := status.String(field.key)
		if status == nil || (i == lastRun && status[field.key] == nil) {
			raw = list.String(field.key)
		}
		values.timestamps[i] = parseTimestamp(raw, location)
	}

	fields := status
	if fields == nil {
		fields = list
	}
	if code, err := strconv.ParseInt(numericText(fields["last_bkp_error_code"]), 10, 64); err == nil {
		values.errorCode = &code
	}
	percent := strings.TrimSpace(strings.TrimSuffix(numericText(fields["last_bkp_progress"]), "%"))
	if value, err := strconv.ParseFloat(percent, 64); err == nil && value >= 0 && value <= 100 {
		ratio := value / 100
		values.progress = &ratio
	}
	return values
}

func numericText(raw json.RawMessage) string {
	if len(raw) != 0 && raw[0] == '"' {
		var value string
		_ = json.Unmarshal(raw, &value)
		return strings.TrimSpace(value)
	}
	return strings.TrimSpace(string(raw))
}

func parseTimestamp(value string, location *time.Location) time.Time {
	for _, layout := range [...]string{"2006/01/02 15:04:05", "2006/01/02 15:04"} {
		if len(value) != len(layout) {
			continue
		}
		parsed, err := time.ParseInLocation(layout, value, location)
		if err == nil && parsed.Format(layout) == value {
			return parsed
		}
	}
	return time.Time{}
}

func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{
		taskInfo, taskStatus, taskDuration, taskError, taskProgress, taskCollection,
		taskCount, up, lastSuccess, scrapeTime, scrapeTotal, scrapeErrors,
	} {
		ch <- d
	}
	for _, field := range timestampFields {
		ch <- field.desc
	}
}

func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	s := c.current.Load()
	gauge := func(d *prometheus.Desc, value float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, value, labels...)
	}

	gauge(up, boolValue(s.up))
	ch <- prometheus.MustNewConstMetric(scrapeTotal, prometheus.CounterValue, float64(s.polls))
	ch <- prometheus.MustNewConstMetric(scrapeErrors, prometheus.CounterValue, float64(s.failures))
	if s.polls != 0 {
		gauge(scrapeTime, s.duration.Seconds())
	}
	if !s.lastSuccess.IsZero() {
		gauge(lastSuccess, float64(s.lastSuccess.Unix()))
	}
	if s.tasks != nil {
		gauge(taskCount, float64(len(s.tasks)))
	}
	for id, task := range s.tasks {
		gauge(taskInfo, 1, id, task.name)
		gauge(taskCollection, boolValue(s.listOK && task.collected), id, task.name)
		for _, status := range statuses {
			gauge(taskStatus, boolValue(status == task.values.result), id, task.name, status)
		}
		for i, field := range timestampFields {
			if t := task.values.timestamps[i]; !t.IsZero() {
				gauge(field.desc, float64(t.Unix()), id, task.name)
			}
		}
		start, end := task.values.timestamps[lastRun], task.values.timestamps[lastEnd]
		if !start.IsZero() && !end.IsZero() && !end.Before(start) {
			gauge(taskDuration, float64(end.Unix()-start.Unix()), id, task.name)
		}
		if task.values.errorCode != nil {
			gauge(taskError, float64(*task.values.errorCode), id, task.name)
		}
		if task.values.progress != nil {
			gauge(taskProgress, *task.values.progress, id, task.name)
		}
	}
}

func boolValue(value bool) float64 {
	if value {
		return 1
	}
	return 0
}
