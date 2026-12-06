package okr

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	okrtemplate "github.com/ybz21/Roami/internal/okr/skills"
)

type projectMainDefinition struct {
	SchemaVersion    int      `json:"schemaVersion"`
	Role             string   `json:"role"`
	InstructionsFile string   `json:"instructionsFile,omitempty"`
	Skills           []string `json:"skills,omitempty"`
}

func seedGuidance(root *os.Root, name string, content []byte) error {
	return publishFile(root, name, content, false)
}

func (s *Store) seedWorkflow(root *os.Root, projectID string) error {
	workflow, err := okrtemplate.Files.ReadFile("okr-development/assets/.roami/okr/AGENTS.md")
	if err != nil {
		return err
	}
	if err := seedGuidance(root, "AGENTS.md", workflow); err != nil {
		return err
	}
	project, err := os.OpenRoot(s.projects()[projectID])
	if err != nil {
		return err
	}
	defer project.Close()
	entry, err := okrtemplate.Files.ReadFile("okr-development/assets/AGENTS.md")
	if err != nil {
		return err
	}
	return seedGuidance(project, "AGENTS.md", entry)
}

func (s *Store) seedProjectWorkspaceLayout(projectID string) error {
	project, err := os.OpenRoot(s.projects()[projectID])
	if err != nil {
		return err
	}
	defer project.Close()
	for _, directory := range []string{"workspaces", "materials"} {
		info, err := project.Lstat(directory)
		if err == nil && !info.IsDir() {
			continue
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		name := path.Join(directory, "README.md")
		if _, err := project.Lstat(name); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		body, err := okrtemplate.Files.ReadFile("okr-development/assets/" + name)
		if err != nil {
			return err
		}
		if err := seedGuidance(project, name, body); err != nil {
			return err
		}
	}
	return nil
}

func seedProjectCapabilities(root *os.Root) error {
	const prefix = projectTemplate
	return fs.WalkDir(okrtemplate.Files, strings.TrimSuffix(prefix, "/"), func(name string, item fs.DirEntry, err error) error {
		if err != nil || item.IsDir() {
			return err
		}
		relative := strings.TrimPrefix(name, prefix)
		if relative != "README.md" && relative != "agents/main.md" && relative != "agents/main.json" && relative != "schedules/daily.json" && relative != "data/.gitignore" && !strings.HasPrefix(relative, "manuals/") && !strings.HasPrefix(relative, "skills/") {
			return nil
		}
		body, err := okrtemplate.Files.ReadFile(name)
		if err != nil {
			return err
		}
		return seedGuidance(root, relative, body)
	})
}

const maxProjectGuidanceBytes = 64 << 10
const maxProjectSkills = 16
const maxConnectorSkills = 32
const projectTemplate = "okr-development/assets/.roami/okr/"

func projectGuidanceSkills(root *os.Root, connectors []SkillConnector, seedMissing bool) ([]ProjectSkill, error) {
	read := func(name string) ([]byte, error) {
		body, err := readFile(root, name, maxProjectGuidanceBytes)
		if seedMissing && errors.Is(err, fs.ErrNotExist) {
			return okrtemplate.Files.ReadFile(projectTemplate + name)
		}
		return body, err
	}
	var main projectMainDefinition
	body, err := read("agents/main.json")
	if err != nil {
		return nil, err
	}
	if err := decodeProjectJSON(body, "agents/main.json", &main); err != nil {
		return nil, err
	}
	if main.SchemaVersion != 1 || main.Role != "main" || main.InstructionsFile != "" && main.InstructionsFile != "main.md" || len(main.Skills) > maxProjectSkills || len(connectors) > maxConnectorSkills {
		return nil, ErrInvalid
	}
	result := make([]ProjectSkill, 0, len(main.Skills)+len(connectors))
	seen, total := map[string]bool{}, 0
	add := func(id, name string, body []byte) error {
		key := strings.ToLower(id)
		total += len(body)
		if seen[key] || len(body) == 0 || !utf8.Valid(body) || total > maxProjectGuidanceBytes {
			return ErrInvalid
		}
		seen[key] = true
		result = append(result, ProjectSkill{id, name, string(body), hashText(body)})
		return nil
	}
	for _, name := range main.Skills {
		parts := strings.Split(name, "/")
		if len(parts) != 3 || parts[0] != "skills" || !identifier.MatchString(parts[1]) || parts[2] != "SKILL.md" {
			return nil, ErrInvalid
		}
		body, err := read(name)
		if err != nil {
			return nil, err
		}
		if err := add(parts[1], name, body); err != nil {
			return nil, err
		}
	}
	for _, connector := range connectors {
		if !identifier.MatchString(connector.ID) {
			return nil, ErrInvalid
		}
		name := path.Join("connectors", connector.ID, "SKILL.md")
		body, err := readFile(root, name, maxProjectGuidanceBytes)
		if err != nil {
			return nil, err
		}
		if !bytes.HasPrefix(body, []byte("---\n")) {
			return nil, ErrInvalid
		}
		if err := add("connector-"+connector.ID, name, body); err != nil {
			return nil, err
		}
	}
	return result, nil
}
