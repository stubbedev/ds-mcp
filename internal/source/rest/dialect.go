package rest

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	actionPrefix = "_"

	search       = "_search"
	multiSearch  = "_msearch"
	count        = "_count"
	multiGet     = "_mget"
	termVectors  = "_termvectors"
	multiVectors = "_mtermvectors"
	eql          = "_eql"
	bulk         = "_bulk"

	maxActionDepth   = 1
	typedActionDepth = 2

	indexList     = "indices"
	collections   = "collections"
	points        = "points"
	oneCollection = "collection"

	bodyParameter     = "source"
	bodyTypeParameter = "source_content_type"
)

var (
	// Everything absent is a write.
	searchReadActions = set(
		search, multiSearch, count, multiGet, termVectors, multiVectors,
		"_async_search", "_field_caps", "_analyze", "_validate", "_explain", "_rank_eval", "_search_shards",
		"_render", "_sql", "_pit", "_terms_enum", "_knn_search", "_mvt",
	)
	eqlReads = set("search", "async_search")

	// Elasticsearch 7 and older take /{index}/{type}/{action}. Any other name in
	// that place is a document id, and a POST to it stores a document.
	typedReadActions = set(search, multiSearch, count, multiGet, termVectors, multiVectors)

	// These act on a GET just as they do on a POST.
	maintenanceActions = set("_refresh", "_flush")

	lineActions = set(multiSearch, bulk)

	qdrantReads = set(
		points,
		"points/scroll", "points/count",
		"points/search", "points/search/batch", "points/search/groups",
		"points/search/matrix/pairs", "points/search/matrix/offsets",
		"points/query", "points/query/batch", "points/query/groups",
		"points/recommend", "points/recommend/batch", "points/recommend/groups",
		"points/discover", "points/discover/batch",
		"facet",
	)
)

func set(names ...string) map[string]struct{} {
	members := make(map[string]struct{}, len(names))
	for _, name := range names {
		members[name] = struct{}{}
	}
	return members
}

func has(members map[string]struct{}, name string) bool {
	_, found := members[name]
	return found
}

// dialect is what one HTTP API does differently from the others.
type dialect struct {
	keyHeader string
	keyPrefix string
	one       string
	many      string
	narrower  string
	list      target
	detail    func(name string) []string

	check               func(target) error
	readsByPost         func(segments []string) bool
	writesByGet         func(segments []string) bool
	takesLines          func(segments []string) bool
	returnsBareDocument func(segments []string) bool
	containers          func(segments []string) []string
}

var searchDialect = dialect{
	keyHeader: headerAuthorization,
	keyPrefix: "ApiKey ",
	one:       "index",
	many:      indexList,
	narrower:  "a smaller `size`, a `_source` filter or `filter_path`",
	list: target{
		segments:   []string{"_cat", indexList},
		parameters: url.Values{formatParameter: {formatJSON}, "h": {"index,health,status,docs.count,store.size"}},
	},
	detail:              func(name string) []string { return []string{name, "_mapping"} },
	check:               checkSearchTarget,
	readsByPost:         searchReadsByPost,
	writesByGet:         searchWritesByGet,
	takesLines:          func(segments []string) bool { action, _ := searchAction(segments); return has(lineActions, action) },
	returnsBareDocument: func(segments []string) bool { action, _ := searchAction(segments); return action == "_source" },
	containers:          indices,
}

var dialects = map[config.Engine]dialect{
	config.Elasticsearch: searchDialect,
	config.OpenSearch:    searchDialect,
	config.Qdrant: {
		keyHeader:           "Api-Key",
		one:                 oneCollection,
		many:                collections,
		narrower:            "a smaller `limit` or fewer fields in `with_payload` and `with_vector`",
		list:                target{segments: []string{collections}},
		detail:              func(name string) []string { return []string{collections, name} },
		check:               checkQdrantTarget,
		readsByPost:         qdrantReadsByPost,
		writesByGet:         never,
		takesLines:          never,
		returnsBareDocument: never,
		containers:          collectionOf,
	},
}

func never([]string) bool { return false }

func (d dialect) reads(method string, segments []string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return !d.writesByGet(segments)
	case http.MethodPost:
		return d.readsByPost(segments)
	default:
		return false
	}
}

func (d dialect) describe(name string) (target, error) {
	if name == currentFolder || name == parentFolder {
		return target{}, errAbove
	}
	if err := checkSegment(name); err != nil {
		return target{}, err
	}
	t := target{segments: d.detail(name)}
	return t, d.check(t)
}

func searchAction(segments []string) (name string, depth int) {
	depth = slices.IndexFunc(segments, func(s string) bool { return strings.HasPrefix(s, actionPrefix) })
	if depth < 0 {
		return "", depth
	}
	return segments[depth], depth
}

func searchReadsByPost(segments []string) bool {
	action, depth := searchAction(segments)
	switch {
	case depth < 0:
		return false
	case depth > maxActionDepth:
		return depth == typedActionDepth && depth == len(segments)-1 && has(typedReadActions, action)
	case action == eql:
		return depth+1 < len(segments) && has(eqlReads, segments[depth+1])
	default:
		return has(searchReadActions, action)
	}
}

func searchWritesByGet(segments []string) bool {
	return slices.ContainsFunc(segments[:min(len(segments), maxActionDepth+1)], func(s string) bool {
		return has(maintenanceActions, s)
	})
}

func checkSearchTarget(t target) error {
	if t.parameters.Has(bodyParameter) || t.parameters.Has(bodyTypeParameter) {
		return errors.New("send the request document in `body`, not in the `source` parameter")
	}
	for _, segment := range t.segments {
		if strings.Contains(segment, separator+actionPrefix) {
			return errors.New("an encoded slash (%2F) must not be followed by an underscore")
		}
	}
	return nil
}

func indices(segments []string) []string {
	if len(segments) == 0 || strings.HasPrefix(segments[0], actionPrefix) {
		return nil
	}
	return strings.Split(segments[0], ",")
}

func qdrantReadsByPost(segments []string) bool {
	const beforeOperation = 2
	return len(segments) > beforeOperation && segments[0] == collections &&
		has(qdrantReads, strings.Join(segments[beforeOperation:], separator))
}

func checkQdrantTarget(t target) error {
	for _, segment := range t.segments {
		if strings.Contains(segment, separator) {
			return errors.New("a qdrant path must not contain an encoded slash (%2F)")
		}
	}
	return nil
}

func collectionOf(segments []string) []string {
	if len(segments) > 1 && segments[0] == collections {
		return segments[1:2]
	}
	return nil
}
