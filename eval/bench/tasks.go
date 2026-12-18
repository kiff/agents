package bench

import (
	"embed"
	"encoding/json"
)

//go:embed tasks/tasks.json
var tasksFS embed.FS

// Tasks are the benchmark's public tasks. The held-out family isn't here: it
// stays in a private store, read by the grader at run time.
func Tasks() ([]Task, error) {
	raw, err := tasksFS.ReadFile("tasks/tasks.json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Tasks []Task `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Tasks, nil
}
