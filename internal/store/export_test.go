package store

// OpenTestPG lends the Postgres helper to tests of the packages built on the store.
// They live here, too, because the tests of one package share the database in turn.
var OpenTestPG = openTestPG
