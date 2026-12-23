package escalationfake

// sentKey is a key of a submitted step, and whether the step sets it.
type sentKey struct {
	name string
	set  bool
}

// notOnKind is the API's refusal of what a step of a kind must leave empty:
// "<path>.<key>: must be empty on a <kind> step" for each key the step sets,
// in the order given (each kind's own list).
func notOnKind(path, kind string, keys []sentKey) []string {
	var messages []string
	for _, key := range keys {
		if key.set {
			messages = append(messages, path+"."+key.name+": must be empty on a "+kind+" step")
		}
	}
	return messages
}
