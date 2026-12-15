package issue

import (
	"github.com/nais/api/internal/graph/ident"
)

type identType int

const (
	identKey identType = iota
	deprecatedGraphQLIdentKey
)

func init() {
	ident.RegisterIdentType(identKey, "I", GetByIdent)
	ident.RegisterIdentType(deprecatedGraphQLIdentKey, "DGI", getDeprecatedGraphQLIssue)
}

func newIdent(id string) ident.Ident {
	return ident.NewIdent(identKey, id)
}
