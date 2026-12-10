package views

import "context"

// Site is what every page shows from the settings, like the footer. The
// server puts it in each request's context, so the pages don't need it as an
// argument.
type Site struct {
	Footer string
}

type siteKey struct{}

func WithSite(ctx context.Context, s Site) context.Context {
	return context.WithValue(ctx, siteKey{}, s)
}

func site(ctx context.Context) Site {
	s, _ := ctx.Value(siteKey{}).(Site)
	return s
}
