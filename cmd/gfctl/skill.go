package main

import (
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

// skillFile is the agent skill that teaches an AI agent to use gfctl. It ships inside the binary,
// so the skill always matches the CLI.
//
//go:embed skill/SKILL.md
var skillFile []byte

// cmdSkill prints the skill, or with "install" writes it where agents find skills.
func cmdSkill(args []string) error {
	fs := flag.NewFlagSet("skill", flag.ContinueOnError)
	dir := fs.String("dir", "", "skills directory (default ~/.claude/skills)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	switch {
	case len(pos) == 0:
		_, err := os.Stdout.Write(skillFile)
		return err
	case len(pos) == 1 && pos[0] == "install":
		return installSkill(*dir)
	default:
		return errors.New("usage: gfctl skill [install [--dir <skills directory>]]")
	}
}

func installSkill(dir string) error {
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, ".claude", "skills")
	}
	target := filepath.Join(dir, "gfctl")
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	path := filepath.Join(target, "SKILL.md")
	if err := os.WriteFile(path, skillFile, 0o600); err != nil {
		return err
	}
	fmt.Println("Installed the gfctl skill:", path)
	return nil
}
