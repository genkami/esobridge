package demo

// The frame shared by every page of the site: the static pages that
// internal/sitegen writes into examples/site/www and the pages this
// program builds (the TODO list and the error pages). Keeping it here lets
// both use the same bytes.

// PageHead is the start of every page up to the title text.
const PageHead = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="stylesheet" href="/style.css">
<title>`

// SiteHeader opens the body: the name of the site and its navigation.
const SiteHeader = `<header class="site">
<a class="brand" href="/">esobridge</a>
<nav>
<a href="/trace.html">How this page got here</a>
<a href="/samples.html">Samples</a>
<a href="/perf.html">Performance</a>
<a href="/sqlite.html">How the TODO works</a>
<a href="/todo/">TODO demo</a>
</nav>
</header>
`

// SiteFooter closes the body.
const SiteFooter = `<footer class="site">
<p>This site is served by an HTTP server written in Brainfuck (<a href="/src/examples/site/site.bf">site.bf</a>) running on esobridge.</p>
</footer>
`

// Page returns a whole page with the given title and main content.
func Page(title, main string) string {
	return PageHead + title + " - esobridge</title>\n</head>\n<body>\n" + SiteHeader +
		"<main>\n" + main + "</main>\n" + SiteFooter + "</body>\n</html>\n"
}
