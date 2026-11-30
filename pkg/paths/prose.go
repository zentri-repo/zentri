// SPDX-License-Identifier: Apache-2.0

package paths

import (
	"regexp"
	"strings"
)

// knownExt are file extensions that make a bare token a path.
var knownExt = map[string]bool{}

func init() {
	for _, e := range strings.Fields(`go mod sum ts tsx js jsx mjs cjs py rb java kt kts rs c h cc cpp hpp cs swift m mm
		php sql sh bash zsh ps1 yaml yml json jsonc toml ini cfg conf env md mdx rst txt html htm css scss
		sass less vue svelte astro dart ex exs erl hrl lua r scala clj cljs proto graphql gql tf tfvars hcl
		xml gradle lock csv tsv ipynb dockerfile tmpl tpl j2 njk`) {
		knownExt[e] = true
	}
}

// bareFiles are file names with no extension that still name a file.
var bareFiles = map[string]bool{
	"dockerfile": true, "makefile": true, "jenkinsfile": true, "procfile": true,
	"gemfile": true, "rakefile": true, "vagrantfile": true, "brewfile": true, "justfile": true,
}

// sourceDirs are first segments that make an extension-less a/b token a path.
var sourceDirs = map[string]bool{
	"api": true, "app": true, "apps": true, "bin": true, "build": true, "cli": true, "cmd": true,
	"components": true, "config": true, "configs": true, "deploy": true, "docs": true,
	"examples": true, "internal": true, "lib": true, "libs": true, "migrations": true,
	"packages": true, "pkg": true, "public": true, "scripts": true, "server": true,
	"services": true, "src": true, "test": true, "tests": true, "tools": true, "web": true,
}

// notPaths are slash tokens that are prose.
var notPaths = map[string]bool{
	"and/or": true, "w/": true, "w/o": true, "i/o": true, "n/a": true, "a/b": true,
	"yes/no": true, "on/off": true, "read/write": true, "client/server": true,
	"input/output": true, "true/false": true, "he/him": true, "she/her": true, "they/them": true,
	// Library names, not files.
	"node.js": true, "vue.js": true, "next.js": true, "nuxt.js": true, "react.js": true,
	"express.js": true, "d3.js": true, "chart.js": true, "three.js": true, "ember.js": true,
	"angular.js": true, "backbone.js": true, "socket.io": true, "alpine.js": true, "nest.js": true,
}

var segmentRE = regexp.MustCompile(`^[\p{L}\p{N}_.@+~-]+$`)

// Token reports whether a whitespace-separated token of prose names a
// repository path, and returns it without surrounding punctuation. It is
// a heuristic: a bare token needs a known extension or file name, and a
// token with slashes needs one of those, a trailing or leading marker,
// three segments, or a source directory first.
func Token(tok string) (string, bool) {
	tok = strings.Trim(tok, "\"'`“”‘’()[]{}<>,;:!?*")
	tok = strings.TrimRight(tok, ".")
	if tok == "" || strings.Contains(tok, "://") || strings.HasPrefix(strings.ToLower(tok), "www.") {
		return "", false
	}
	lower := strings.ToLower(tok)
	if notPaths[lower] || strings.HasPrefix(tok, "/") || strings.HasPrefix(tok, "~") {
		return "", false
	}
	trimmed := strings.TrimPrefix(strings.TrimSuffix(tok, "/"), "./")
	segs := strings.Split(trimmed, "/")
	for _, s := range segs {
		if s == "" || !segmentRE.MatchString(s) {
			return "", false
		}
	}
	last := strings.ToLower(segs[len(segs)-1])
	_, ext, hasExt := cutLast(last, ".")
	named := bareFiles[last] || (hasExt && knownExt[ext] && !strings.HasPrefix(last, "."))
	if len(segs) == 1 {
		// "e.g." and "v1.2" are not files, so a bare token needs a known
		// extension or file name.
		return trimmed, named || (strings.HasPrefix(last, ".") && len(last) > 2 && !strings.Contains(last[1:], "."))
	}
	switch {
	case named, strings.HasSuffix(tok, "/"), strings.HasPrefix(tok, "./"), len(segs) >= 3, sourceDirs[strings.ToLower(segs[0])]:
		return trimmed, true
	}
	return "", false
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}
