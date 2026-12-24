package config

// postgresLocation has nothing to read in the live demo, which never uses
// Postgres. Leaving the parser out makes its download a fifth smaller.
func postgresLocation(string) (host string, port int, database string) { return "", 0, "" }
