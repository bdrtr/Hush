package hush

import (
	"fmt"
	"strings"

	"github.com/bdrtr/hush/openapi"
)

// buildOpenAPI renders the OpenAPI document from all registered routes. Called
// once at freeze; the result is served as a static byte slice.
func (a *App) buildOpenAPI() []byte {
	docs := make([]openapi.RouteDoc, 0, len(a.routes))
	for _, rd := range a.routes {
		docs = append(docs, openapi.RouteDoc{
			Method:      rd.method.String(),
			Path:        rd.pattern,
			Summary:     rd.info.summary,
			Description: rd.info.description,
			Tags:        rd.info.tags,
			ReqType:     rd.info.reqType,
			RespType:    rd.info.respType,
			RespStatus:  rd.info.respStatus,
		})
	}
	title := a.cfg.OpenAPITitle
	if title == "" {
		title = a.cfg.Name
	}
	spec, err := openapi.Build(openapi.Info{
		Title:       title,
		Version:     a.cfg.OpenAPIVersion,
		Description: a.cfg.OpenAPIDescription,
	}, docs)
	if err != nil {
		return []byte(`{"openapi":"3.0.3","info":{"title":"Hush API","version":"0.1.0"},"paths":{}}`)
	}
	return spec
}

// ServeSwaggerUI registers a Swagger UI at path and the OpenAPI JSON at
// path+"/openapi.json". Call it before Run so the routes are frozen in.
func (a *App) ServeSwaggerUI(path string) {
	if path == "" {
		path = "/docs"
	}
	specPath := strings.TrimRight(path, "/") + "/openapi.json"
	a.GET(specPath, func(c *Ctx) {
		c.Bytes(200, "application/json; charset=utf-8", a.openapiSpec)
	}).WithSummary("OpenAPI 3.0 document").WithTags("meta")
	a.GET(path, func(c *Ctx) {
		c.Bytes(200, "text/html; charset=utf-8", swaggerHTML(specPath))
	}).WithSummary("Swagger UI").WithTags("meta")
}

func swaggerHTML(specURL string) []byte {
	return []byte(fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <title>Hush — API Docs</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css">
  <style>body{margin:0;background:#0b1220}</style>
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    window.onload = function () {
      window.ui = SwaggerUIBundle({ url: %q, dom_id: '#swagger-ui', deepLinking: true });
    };
  </script>
</body>
</html>`, specURL))
}
