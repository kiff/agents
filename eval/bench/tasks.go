package bench

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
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
	return ParseTasks(raw)
}

// ParseTasks reads a tasks file strictly: a field the benchmark doesn't know
// is an error, never a task that loads without it (the held-out family is
// read this way at run time too).
func ParseTasks(raw []byte) ([]Task, error) {
	var doc struct {
		Tasks []Task `json:"tasks"`
		Note  string `json:"note"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("a tasks file: %w", err)
	}
	return doc.Tasks, nil
}
