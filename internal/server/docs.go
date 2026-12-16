package server

import (
	"github.com/gofiber/fiber/v3"

	"github.com/mr-keshavraj/avenza-backend/api"
)

const docsPath = APIPrefix + "/docs"

// swaggerUIPage renders Swagger UI against the embedded OpenAPI spec.
// Only served when API_DOCS_ENABLED is true (off by default in production).
const swaggerUIPage = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>AVENZA API</title>
  <link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui.css">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5/swagger-ui-bundle.js" crossorigin></script>
  <script>
    window.ui = SwaggerUIBundle({ url: "` + docsPath + `/openapi.yaml", dom_id: "#swagger-ui" });
  </script>
</body>
</html>`

func registerDocs(app *fiber.App) {
	app.Get(docsPath, func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
		return c.SendString(swaggerUIPage)
	})
	app.Get(docsPath+"/openapi.yaml", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, "application/yaml; charset=utf-8")
		return c.Send(api.OpenAPISpec)
	})
}
