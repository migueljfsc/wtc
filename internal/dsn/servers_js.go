package dsn

// Location has nothing to read in the live demo, which has no server to talk to.
// Leaving the parsers out makes its download a fifth smaller.
func Location(string, string) (host string, port int, database string) { return "", 0, "" }
