package router

import (
	"net/http"

	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type resourceWrite struct {
	wiring.ResourceView
	Skipped []resource.Skip `json:"skipped,omitempty"`
}

func writeResource(w http.ResponseWriter, r *http.Request, d Deps, c resource.Resource, skipped []resource.Skip, status int) {
	views, err := d.ResourceViews(r.Context(), []resource.Resource{c})
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	out := resourceWrite{ResourceView: views[0], Skipped: skipped}
	if status == http.StatusCreated {
		httpx.Created(w, out)
		return
	}
	httpx.OK(w, out)
}

type findingWrite struct {
	wiring.FindingView
	Skipped []finding.Skip `json:"skipped,omitempty"`
}

func writeFinding(w http.ResponseWriter, r *http.Request, d Deps, f finding.Finding, skipped []finding.Skip, status int) {
	views, err := d.FindingViews(r.Context(), []finding.Finding{f})
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	out := findingWrite{FindingView: views[0], Skipped: skipped}
	if status == http.StatusCreated {
		httpx.Created(w, out)
		return
	}
	httpx.OK(w, out)
}

func writeExpkitIntake(w http.ResponseWriter, r *http.Request, d Deps, intake expkit.Intake, status int) {
	views, err := d.ExpkitIntakeViews(r.Context(), []expkit.Intake{intake})
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	if status == http.StatusCreated {
		httpx.Created(w, views[0])
		return
	}
	httpx.OK(w, views[0])
}
