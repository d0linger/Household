package web

import "household/internal/store"

// errInvalidSearch answers a search term that value.ValidSearch rejects. Search
// fields carry maxlength value.SearchLimit, so only edited addresses and text
// PostgreSQL cannot store reach it.
var errInvalidSearch = store.Invalid{Message: "Suchbegriff ist ungültig oder zu lang"}
