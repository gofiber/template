package jinja

import (
	"fmt"

	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/nodes"
	"github.com/nikolalohinski/gonja/v2/parser"
	"github.com/nikolalohinski/gonja/v2/tokens"
)

// includeTag replaces gonja's include tag, which reads and parses the file
// again on every render. It executes the template Load has already parsed.
type includeTag struct {
	location      *tokens.Token
	filename      nodes.Expression
	templates     map[string]*exec.Template
	ignoreMissing bool
}

// includeParser accepts the syntax of gonja's tag. The context modifiers have
// no effect there either: an included template always sees the context.
func includeParser(templates map[string]*exec.Template) parser.ControlStructureParser {
	return func(p, args *parser.Parser) (nodes.ControlStructure, error) {
		tag := &includeTag{location: p.Current(), templates: templates}

		filename, err := args.ParseExpression()
		if err != nil {
			return nil, fmt.Errorf("include: %w", err)
		}
		tag.filename = filename

		if args.MatchName("ignore") != nil {
			if args.MatchName("missing") == nil {
				return nil, fmt.Errorf("include: %w", args.Error("expected 'missing' after 'ignore'", args.Current()))
			}
			tag.ignoreMissing = true
		}
		if args.MatchName("with", "without") != nil && args.MatchName("context") == nil {
			return nil, fmt.Errorf("include: %w", args.Error("expected 'context'", args.Current()))
		}
		if !args.End() {
			return nil, fmt.Errorf("include: %w", args.Error("malformed arguments", args.Current()))
		}
		return tag, nil
	}
}

func (t *includeTag) Position() *tokens.Token {
	return t.location
}

func (t *includeTag) String() string {
	return fmt.Sprintf("include(%s)", t.filename)
}

func (t *includeTag) Execute(r *exec.Renderer, _ *nodes.ControlStructureBlock) error {
	filename := r.Eval(t.filename)
	if filename.IsError() {
		return fmt.Errorf("unable to evaluate filename: %w", filename)
	}

	resolved, err := r.Loader.Resolve(filename.String())
	if err != nil {
		if t.ignoreMissing {
			return nil
		}
		return fmt.Errorf("failed to resolve filename: %w", err)
	}
	if err := exec.NewRenderer(r.Environment, r.Output, r.Config, r.Loader, t.templates[resolved]).Execute(); err != nil {
		return fmt.Errorf("include %s: %w", resolved, err)
	}
	return nil
}
