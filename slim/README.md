---
id: slim
title: Slim
---

![Release](https://img.shields.io/github/v/tag/gofiber/template?filter=slim*)
[![Discord](https://img.shields.io/discord/704680098577514527?style=flat&label=%F0%9F%92%AC%20discord&color=00ACD7)](https://gofiber.io/discord)
![Test](https://github.com/gofiber/template/workflows/Tests%20Slim/badge.svg)

Slim is a template engine created by [mattn](https://github.com/mattn/go-slim), to see the original syntax documentation please [click here](https://rubydoc.info/gems/slim/frames)

## Installation

Go version support: We only support the latest two versions of Go. Visit https://go.dev/doc/devel/release for more information.

```
go get github.com/gofiber/template/slim/v3
```

## Basic Example

_**./views/index.slim**_
```html
== render("partials/header.slim")

h1 = Title

== render("partials/footer.slim")
```
_**./views/partials/header.slim**_
```html
h2 Header
```
_**./views/partials/footer.slim**_
```html
h2 Footer
```
_**./views/partials/meta.slim**_
```html
meta name="viewport" content="width=device-width"
```
_**./views/layouts/main.slim**_
```html
doctype html
html
  head
    title Main
    == render("partials/meta.slim")
  body
    == embed
```

```go
package main

import (
	"log"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/template/slim/v3"

	// "net/http" // embedded system
)

func main() {
	// Create a new engine
	engine := slim.New("./views", ".slim")

	// Or from an embedded system
	// See github.com/gofiber/embed for examples
	// engine := slim.NewFileSystem(http.Dir("./views"), ".slim")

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

## Partials

`render` takes a file name with its extension. It is looked up below the views directory, or in the file system given to `NewFileSystem`, and then below the directory the app was in when it loaded the templates. Absolute names work too. go-slim drops their leading slash, so `render("srv/page.slim")` also finds `/srv/page.slim` if neither directory has the file. Do not build the name from user input.
