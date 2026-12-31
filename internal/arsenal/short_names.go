package arsenal

// distinctShortNames are product names under five letters that are still
// unmistakable: the word is the product and nothing else, so a challenge that
// uses it means the product whether or not a version stands beside it.
//
// A short name is left out when the word is also ordinary English or the term
// of every project (ray, next, git, pip, npm, ad, pb, kuma), or a command a
// challenge names for other reasons (sudo): such a name is the product only
// when a version stands beside it, and a hint built on the word alone would
// send operators of unrelated challenges at the wrong CVEs.
var distinctShortNames = map[string]bool{
	"dify": true, "gogs": true, "n8n": true, "nuxt": true,
	"php": true, "solr": true, "vite": true, "vllm": true,
}

// nameIsDistinct says whether a product name, found as a word in a text,
// means that product. Names of five letters or more are taken as distinct
// unless they are ordinary English words (generic, passed in); shorter ones
// only when listed in distinctShortNames.
func nameIsDistinct(needle string, generic map[string]bool) bool {
	if len(needle) >= 5 {
		return !generic[needle]
	}
	return distinctShortNames[needle]
}
