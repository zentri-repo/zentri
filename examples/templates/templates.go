// SPDX-License-Identifier: Apache-2.0

// Package templates embeds the starter projects that zt new writes. Each is a
// folder with a template.json, which describes it and lists task ideas, and
// the project's files. No template needs a package install.
package templates

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

//go:embed all:hello-world all:node-api all:python-cli
var files embed.FS

const manifest = "template.json"

// Task is a prompt to paste after zt start.
type Task struct {
	Prompt string `json:"prompt"`
	// Shows says what the task is there to show.
	Shows string `json:"shows"`
}

// Command starts the task in a coordinator project, or in the person's default
// project when project is empty. No prompt holds a character that is special to
// a shell inside double quotes.
func (t Task) Command(project string) string {
	if project == "" {
		return fmt.Sprintf("zt start \"%s\"", t.Prompt)
	}
	return fmt.Sprintf("zt start --project %s \"%s\"", project, t.Prompt)
}

// Template is one starter project.
type Template struct {
	Name        string `json:"-"`
	Description string `json:"description"`
	// Run is the command that runs the project.
	Run   string `json:"run"`
	Tasks []Task `json:"tasks"`
}

// All returns every template, by name.
func All() ([]Template, error) {
	dirs, err := files.ReadDir(".")
	if err != nil {
		return nil, err
	}
	all := make([]Template, 0, len(dirs))
	for _, d := range dirs {
		data, err := files.ReadFile(path.Join(d.Name(), manifest))
		if err != nil {
			return nil, err
		}
		t := Template{Name: d.Name()}
		if err := json.Unmarshal(data, &t); err != nil {
			return nil, fmt.Errorf("%s/%s: %w", d.Name(), manifest, err)
		}
		all = append(all, t)
	}
	return all, nil
}

// Files returns the project's files by slash-separated path, with a TASKS.md
// made from its task ideas for a coordinator project.
func (t Template) Files(project string) (map[string][]byte, error) {
	out := map[string][]byte{"TASKS.md": t.tasks(project)}
	err := fs.WalkDir(files, t.Name, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Base(name) == manifest || strings.Contains(name, "__pycache__") {
			return err
		}
		data, err := files.ReadFile(name)
		out[strings.TrimPrefix(name, t.Name+"/")] = data
		return err
	})
	return out, err
}

func (t Template) tasks(project string) []byte {
	var b strings.Builder
	b.WriteString("# Task ideas\n\nRun any of these in this folder. Each starts an agent on its own branch.\n")
	for _, task := range t.Tasks {
		fmt.Fprintf(&b, "\n%s\n\n```sh\n%s\n```\n", task.Shows, task.Command(project))
	}
	return []byte(b.String())
}
