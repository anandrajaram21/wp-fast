package mcp

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/errs"
)

const sitesURI = "wpf://sites"

func registerResources(s *mcp.Server, a *app.App) {
	s.AddResource(&mcp.Resource{URI: sitesURI, Name: "sites", Title: "Local WordPress sites", Description: "All sites with status and URL.", MIMEType: "application/json"},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			sites, err := a.List(ctx)
			if err != nil {
				return nil, err
			}
			return jsonResource(req.Params.URI, SitesOutput{Sites: sites})
		})
	s.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: sitesURI + "/{site}", Name: "site", Title: "Site details", Description: "Full details of one site (same as site_info).", MIMEType: "application/json"},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			name, err := url.PathUnescape(strings.TrimPrefix(req.Params.URI, sitesURI+"/"))
			if err != nil || name == "" {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			info, err := a.Info(ctx, name)
			if errs.Is(err, errs.NotFound) {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			if err != nil {
				return nil, err
			}
			return jsonResource(req.Params.URI, info)
		})
}

func jsonResource(uri string, v any) (*mcp.ReadResourceResult, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "application/json", Text: string(b)}}}, nil
}
