//go:build ignore

package main

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"strconv"
)

type importSpec struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Path string `json:"path"`
}

func main() {
	if err := printImports(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func printImports() error {
	var files []string
	if err := json.NewDecoder(os.Stdin).Decode(&files); err != nil {
		return err
	}
	positions := token.NewFileSet()
	output := json.NewEncoder(os.Stdout)
	for _, file := range files {
		source, err := parser.ParseFile(positions, file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range source.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fmt.Errorf("%s: %w", positions.Position(spec.Path.Pos()), err)
			}
			entry := importSpec{file, positions.Position(spec.Path.Pos()).Line, path}
			if err := output.Encode(entry); err != nil {
				return err
			}
		}
	}
	return nil
}
