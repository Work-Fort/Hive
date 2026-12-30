module github.com/Work-Fort/Hive/tests/e2e

go 1.26

replace github.com/Work-Fort/Hive => ../../

replace github.com/Work-Fort/Hive/client => ../../client

require (
	github.com/Work-Fort/Hive/client v0.0.0-00010101000000-000000000000
	github.com/Work-Fort/Proto v0.153.1-0.20261230072839-80073e1015b0
	github.com/jackc/pgx/v5 v5.9.2
	github.com/lestrrat-go/jwx/v2 v2.1.6
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/decred/dcrd/dcrec/secp256k1/v4 v4.4.0 // indirect
	github.com/goccy/go-json v0.10.3 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	github.com/lestrrat-go/blackmagic v1.0.3 // indirect
	github.com/lestrrat-go/httpcc v1.0.1 // indirect
	github.com/lestrrat-go/httprc v1.0.6 // indirect
	github.com/lestrrat-go/iter v1.0.2 // indirect
	github.com/lestrrat-go/option v1.0.1 // indirect
	github.com/segmentio/asm v1.2.0 // indirect
	golang.org/x/crypto v0.32.0 // indirect
	golang.org/x/sync v0.17.0 // indirect
	golang.org/x/sys v0.31.0 // indirect
	golang.org/x/text v0.29.0 // indirect
)
