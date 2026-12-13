// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/examples/templates"
)

// projectName is the coordinator's rule for a project name.
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func newNewCmd(d Deps) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "new [TEMPLATE [FOLDER]]",
		Short: "Create a small starter project with tasks ready to run",
		Long: `Create a starter project from TEMPLATE in FOLDER, which defaults to the
template's name and must be missing or empty. Without arguments, list the
templates.

zt new makes FOLDER a git repository with one commit, and adds a project of
the same name to your coordinator, which needs the lead or admin role. With
--project it uses a project you already have. TASKS.md in the folder lists
tasks to start.`,
		Args: cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return d.listTemplates()
			}
			dir := args[0]
			if len(args) == 2 {
				dir = args[1]
			}
			return d.newProject(cmd.Context(), args[0], dir, project)
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "use this coordinator project, by name or ID, instead of adding one")
	return cmd
}

func (d Deps) listTemplates() error {
	all, err := templates.All()
	if err != nil {
		return err
	}
	for _, t := range all {
		fmt.Fprintf(d.Stdout, "%-12s  %s\n", t.Name, t.Description)
	}
	fmt.Fprintf(d.Stdout, "\nCreate one with: zt new %s\n", all[0].Name)
	return nil
}

func findTemplate(name string) (templates.Template, error) {
	all, err := templates.All()
	if err != nil {
		return templates.Template{}, err
	}
	names := make([]string, len(all))
	for i, t := range all {
		if t.Name == name {
			return t, nil
		}
		names[i] = t.Name
	}
	return templates.Template{}, fmt.Errorf("no template %q; the templates are %s", name, strings.Join(names, ", "))
}

func (d Deps) newProject(ctx context.Context, template, dir, project string) error {
	t, err := findTemplate(template)
	if err != nil {
		return err
	}
	dir, err = d.abs(dir)
	if err != nil {
		return err
	}
	if err := emptyFolder(dir); err != nil {
		return err
	}
	c, err := d.connect()
	if err != nil {
		return fmt.Errorf("%w; or run zt quickstart for a coordinator on this machine", err)
	}
	if project == "" {
		project = filepath.Base(dir)
		if !projectName.MatchString(project) {
			return fmt.Errorf("%q cannot name a project; use a folder of lowercase letters, digits and dashes, or pass --project", project)
		}
		err = ensureProject(ctx, c.api, project)
		if client.HasStatus(err, http.StatusForbidden) {
			return fmt.Errorf("only a lead or an admin may add a project; pass --project with one you have: %w", err)
		}
	} else {
		var p client.Project
		p, err = d.project(ctx, c, project)
		project = p.Name
	}
	if err != nil {
		return err
	}
	if err := writeTemplate(ctx, t, dir, project); err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Created %s in %s.\n", t.Name, dir)
	d.printTasks(t, dir, project)
	return nil
}

// abs resolves dir against the working directory of Deps.
func (d Deps) abs(dir string) (string, error) {
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir), nil
	}
	wd, err := d.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(wd, dir), nil
}

var errNotEmpty = errors.New("is not empty; name another folder")

// emptyFolder refuses a path that holds anything.
func emptyFolder(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s %w", dir, errNotEmpty)
	}
	return nil
}

// writeTemplate writes the project's files to dir and commits them.
func writeTemplate(ctx context.Context, t templates.Template, dir, project string) error {
	files, err := t.Files(project)
	if err != nil {
		return err
	}
	for name, data := range files {
		dest := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil { //nolint:gosec // G301: a project folder, like git clone makes.
			return err
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil { //nolint:gosec // G306: project files, with no secret.
			return err
		}
	}
	// zt start branches from a commit. The identity and the switches keep the
	// person's name, signing key and hooks out of a commit they did not make.
	for _, args := range [][]string{
		{"-c", "init.defaultBranch=main", "init", "-q"},
		{"add", "-A"},
		{
			"-c", "user.name=Zentri", "-c", "user.email=noreply@zentri.dev", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
			"commit", "-q", "-m", "Start from the " + t.Name + " template",
		},
	} {
		if _, err := runGit(ctx, dir, args...); err != nil {
			return fmt.Errorf("make %s a git repository: %w", dir, err)
		}
	}
	return nil
}

// printTasks shows the first tasks to run in a new project.
func (d Deps) printTasks(t templates.Template, dir, project string) {
	if path, err := local.ConfigPath(d.Getenv); err == nil && d.Getenv("ZENTRI_PROJECT") == "" {
		if cfg, err := local.ReadConfig(path); err == nil && cfg.Project == project {
			project = "" // zt start uses the default project
		}
	}
	fmt.Fprintf(d.Stdout, "\nStart your first agent:\n\n  cd %s\n  %s\n", shellPath(dir), t.Tasks[0].Command(project))
	fmt.Fprintf(d.Stdout, "\nThen, in a second terminal, see Zentri catch the same task:\n\n  cd %s\n  %s\n", shellPath(dir), t.Tasks[repeated(t)].Command(project))
	fmt.Fprintln(d.Stdout, "\nMore ideas are in TASKS.md.")
}

// repeated is the first task with the same ticket as the first one.
func repeated(t templates.Template) int {
	ticket := func(task templates.Task) string {
		s, _, _ := strings.Cut(task.Prompt, ":")
		return s
	}
	i := slices.IndexFunc(t.Tasks[1:], func(task templates.Task) bool { return ticket(task) == ticket(t.Tasks[0]) })
	return i + 1
}

// shellPath quotes a path for a person to paste, when it needs it.
func shellPath(p string) string {
	if strings.IndexFunc(p, func(r rune) bool {
		return !strings.ContainsRune("/._-~+:\\", r) && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}
