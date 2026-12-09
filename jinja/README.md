---
id: jinja
title: Jinja
---

![Release](https://img.shields.io/github/v/tag/gofiber/template?filter=jinja*)
[![Discord](https://img.shields.io/discord/704680098577514527?style=flat&label=%F0%9F%92%AC%20discord&color=00ACD7)](https://gofiber.io/discord)
![Test](https://github.com/gofiber/template/workflows/Tests%20Jinja/badge.svg)

Jinja is a template engine rendered by [gonja](https://github.com/nikolalohinski/gonja), a pure Go implementation of [Jinja](https://jinja.palletsprojects.com/) created by NikolaLohinski. To see the original syntax documentation please [click here](https://jinja.palletsprojects.com/en/stable/templates/), and see gonja's [documentation](https://github.com/nikolalohinski/gonja/tree/master/docs) for the filters, tests and functions it implements.

## Installation

Go version support: We only support the latest two versions of Go. Visit https://go.dev/doc/devel/release for more information.

```
go get github.com/gofiber/template/jinja
```

## Basic Example

_**./views/index.jinja**_
```html
{% include "partials/header.jinja" %}

<h1>{{ Title }}</h1>

{% include "partials/footer.jinja" %}
```
_**./views/partials/header.jinja**_
```html
<h2>Header</h2>
```
_**./views/partials/footer.jinja**_
```html
<h2>Footer</h2>
```
_**./views/layouts/main.jinja**_
```html
<!DOCTYPE html>
<html>

<head>
  <title>Main</title>
</head>

<body>
  {{ embed }}
</body>

</html>
```

```go
package main

import (
	"log"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/template/jinja"
)

func main() {
	// Create a new engine
	engine := jinja.New("./views", ".jinja")

	// Or from a file system (see "Using an embedded file system" below for embed.FS)
	// engine := jinja.NewFileSystem(http.Dir("./views"), ".jinja")

	// Pass the engine to the Views
	app := fiber.New(fiber.Config{
		Views: engine,
	})

	app.Get("/", func(c fiber.Ctx) error {
		// Render index
		return c.Render("index", fiber.Map{
			"Title": "Hello, World!",
		})
	})

	app.Get("/layout", func(c fiber.Ctx) error {
		// Render index within layouts/main
		return c.Render("index", fiber.Map{
			"Title": "Hello, World!",
		}, "layouts/main")
	})

	log.Fatal(app.Listen(":3000"))
}
```

### Template names in `include`, `extends` and `import`

Names are resolved from the views directory, as Jinja does, whichever template they are written in: `{% include "partials/header.jinja" %}` reads `./views/partials/header.jinja` from `./views/pages/about.jinja` too. A name that would leave the views directory, such as `../config.jinja`, is not found.

In a template that `extends` another, write `{% import %}` and `{% from ... import %}` inside the block that uses them. gonja v2.10.0 does not pass a top-level import on to the blocks.

### Using an embedded file system

Point `NewFileSystem` at the directory that holds the templates, for example with `fs.Sub`:

```go
//go:embed views
var viewsAssets embed.FS

func main() {
	views, err := fs.Sub(viewsAssets, "views")
	if err != nil {
		log.Fatal(err)
	}

	engine := jinja.NewFileSystem(http.FS(views), ".jinja")

	app := fiber.New(fiber.Config{
		Views: engine,
	})

	// ...
}
```

### Register and use custom functions

Functions are global functions in the templates, called by name:

```go
engine := jinja.New("./views", ".jinja")

engine.AddFunc("isAdmin", func(user string) bool {
	return user == "admin"
})
```

```html
{% if isAdmin(User) %}
<h1>Hello, Admin!</h1>
{% endif %}
```

A function may return a second value of type `error`, which fails the render. Functions are read when the templates load, so register them before the first render, or turn on `Reload`.

### Delimiters

`Delims` sets the delimiters of the variable tags, `{{` and `}}` by default. Block tags stay `{%` and `%}`.

```go
engine.Delims("[[", "]]")
```

### AutoEscape is enabled by default

When you create a new instance of the `Engine`, auto-escape is **enabled by default**. This setting automatically escapes output, providing a critical security measure against Cross-Site Scripting (XSS) attacks.

The layout receives the rendered template already escaped, so `{{ embed }}` is not escaped a second time.

gonja v2.10.0 escapes only string values ([gonja#131](https://github.com/NikolaLohinski/gonja/issues/131)). Lists, maps, `[]byte` and `fmt.Stringer` values are printed unescaped, so pass user input as strings, loop over the items, or use the `e` filter:

```html
{{ tags | e }}
```

### Disabling Auto-Escape

Auto-escaping can be disabled if necessary, using the `SetAutoEscape` method. The templates are loaded again with the new setting on the next render.

```go
engine := jinja.New("./views", ".jinja")
engine.SetAutoEscape(false)
```

A single value can be marked as safe in the template with the `safe` filter:

```html
<div>{{ trustedHTML | safe }}</div>
```

gonja v2.10.0 returns the output of `super()` as plain text, so with auto-escape on, a parent block's markup is escaped a second time. Pass it through `safe`; the parent's own variables were escaped when it rendered:

```html
{% block content %}{{ super() | safe }}<p>more</p>{% endblock %}
```

### Security Implications of Disabling Auto-Escape

Disabling auto-escape should be approached with caution. It can expose your application to XSS attacks, where malicious scripts are injected into web pages. Without auto-escaping, there is a risk of rendering harmful HTML or JavaScript from user-supplied data.

It is advisable to keep auto-escape enabled unless there is a strong reason to disable it. If you do disable it, ensure all user-supplied content is thoroughly sanitized and validated to avoid XSS vulnerabilities.
