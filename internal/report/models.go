package report

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/tweety53/flow-eval/internal/store"
)

// modelOption is a choice of model and effort: every run of a model, however the model was passed, or,
// with a version, only the trials that reported that version.
type modelOption struct {
	family  string
	version string // as in 5.6; "" for the whole family
	effort  string
	shown   string // the family as its runs show it
	place   int    // the family's place in order of first run, which fixes its colour and mark
}

func (o modelOption) name() string {
	if o.version == "" {
		return o.family
	}
	return o.family + "-" + o.version
}

// label names o in the selector.
func (o modelOption) label() string {
	if o.effort == "" {
		return o.name()
	}
	return o.name() + " · " + o.effort
}

// row names o as a run's row does.
func (o modelOption) row() string {
	if o.version == "" {
		return o.shown
	}
	return modelLabel(o.name(), o.effort)
}

func (o modelOption) query() string {
	return "model=" + url.QueryEscape(o.name()) + "&effort=" + url.QueryEscape(o.effort)
}

// series names the results compared and counted together: those of o's family at its effort.
func (o modelOption) series() string { return modelLabel(o.family, o.effort) }

func (o modelOption) sameFamily(other modelOption) bool { return o.series() == other.series() }

// _claudeModel matches an alias or an id of claude, as in sonnet, sonnet-5.6, or claude-sonnet-5-6-20261001.
var _claudeModel = regexp.MustCompile(`^(?:claude-)?([a-z]+)(?:-(\d{1,2})(?:[.-](\d{1,2}))?)?(?:-\d{8})?(?:\[1m\])?$`)

// passedModel reads what a run was asked for. The version is "" unless the name pins one; agy never
// tells it, so its models have none.
func passedModel(harness, model, effort string) modelOption {
	o := modelOption{family: model, effort: effort}
	if harness == "agy" {
		o.family = strings.TrimSuffix(model, "-"+effort)
		o.shown = modelLabel(model, effort)
		return o
	}
	if m := _claudeModel.FindStringSubmatch(model); m != nil {
		o.family, o.version = m[1], m[2]
		if m[3] != "" {
			o.version += "." + m[3]
		}
	}
	o.shown = modelLabel(o.family, effort)
	return o
}

// reportedVersion is the version of family a trial ran on, given the comma-separated models it
// reported. It is "" when none or more than one was reported, and always for agy, which only repeats
// the name it was given.
func reportedVersion(harness, family, reported string) string {
	if harness == "agy" {
		return ""
	}
	version := ""
	for name := range strings.SplitSeq(reported, ", ") {
		o := passedModel(harness, name, "")
		if o.family != family || o.version == "" || o.version == version {
			continue
		}
		if version != "" {
			return ""
		}
		version = o.version
	}
	return version
}

// ranOn is the version a trial of a run passed as o ran on: the one it reported, or the pinned one
// when it reported nothing.
func (o modelOption) ranOn(harness, reported string) string {
	if reported == "" {
		return o.version
	}
	return reportedVersion(harness, o.family, reported)
}

// modelOptions lists every model that has a run, in order of its first one, each followed by the
// versions its trials ran on.
func modelOptions(reported []store.ReportedModel) []modelOption {
	var families []modelOption
	versions := map[string][]string{} // by series
	for _, r := range reported {
		o := passedModel(r.Harness, r.Model, r.Effort)
		v, series := o.ranOn(r.Harness, r.Reported), o.series()
		o.version = ""
		if !slices.ContainsFunc(families, o.sameFamily) {
			o.place = len(families)
			families = append(families, o)
		}
		if v != "" && !slices.Contains(versions[series], v) {
			versions[series] = append(versions[series], v)
		}
	}
	var out []modelOption
	for _, o := range families {
		out = append(out, o)
		for _, v := range versions[o.series()] {
			o.version = v
			out = append(out, o)
		}
	}
	return out
}
