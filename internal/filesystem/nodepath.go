package filesystem

/*
#include "helpers.h"
*/
import "C"

import (
	"path/filepath"
	"slices"
)

// nodePath is the path to a node, containing the names and the original names of the nodes from the root to it,
// with the root's empty name first.
type nodePath struct {
	names     []string
	origNames []string
}

// rootPath returns the path to the root node
func rootPath() nodePath {
	return nodePath{names: []string{""}, origNames: []string{""}}
}

// child returns the path to the child of this path's node with the name `name` and the original name `origName`
func (p nodePath) child(name, origName string) nodePath {
	return nodePath{names: append(p.names, name), origNames: append(p.origNames, origName)}
}

// String returns the path joined with the OS path separator
func (p nodePath) String() string {
	return filepath.Join(p.names...)
}

// getNodePath returns the path to `node` by walking up the tree
func getNodePath(node *C.node_t) nodePath {
	p := nodePath{}
	for prnt := node; prnt != nil; prnt = prnt.parent {
		p.names = append(p.names, toGoStr(prnt.name))
		p.origNames = append(p.origNames, toGoStr(prnt.orig_name))
	}
	slices.Reverse(p.names)
	slices.Reverse(p.origNames)

	return p
}
