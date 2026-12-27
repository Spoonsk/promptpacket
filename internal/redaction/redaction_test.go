package redaction

import (
	"reflect"
	"strings"
	"testing"
)

func TestRedactExactAndIdempotent(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "openai-legacy-key",
			in:         "Use sk-CORPUSfakekey000000000000000000000000 for the call.",
			want:       "Use [REDACTED:api-key] for the call.",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "openai-project-key",
			in:         "sk-proj-CORPUSfake000000000000000000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "anthropic-key",
			in:         "key sk-ant-api03-CORPUSfakekey00000000000000000000000000000000",
			want:       "key [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "aws-access-key-id",
			in:         "AWS_ACCESS_KEY_ID=AKIAEXAMPLE000000000",
			want:       "AWS_ACCESS_KEY_ID=[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "github-classic-in-auth-header",
			in:         "Authorization: token ghp_CORPUSfake0000000000000000000000000000",
			want:       "Authorization: token [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "github-fine-grained",
			in:         "github_pat_CORPUSfake000000000000000000000000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "gitlab-pat",
			in:         "glpat-CORPUSfake0000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "slack-token",
			in:         "xoxb-CORPUS-000000000000-FAKESYNTH",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "stripe-key",
			in:         "sk_live_CORPUSfakeFAKE66",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "google-api-key",
			in:         "AIzaCORPUSfake0000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "sendgrid-key",
			in:         "SG.CORPUSfake0000000000.CORPUSfake0000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "npm-token",
			in:         "npm_CORPUSfake00000000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "pypi-token",
			in:         "pypi-CORPUSfake00000000000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "huggingface-token",
			in:         "hf_CORPUSfake00000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "bearer-header-value-only",
			in:         "Authorization: Bearer CORPUSopaqueToken1234567890abcdef",
			want:       "Authorization: Bearer [REDACTED:bearer-token]",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bearer-prose",
			in:         "Send Bearer CORPUSproseToken1234567890abcdef in the header.",
			want:       "Send Bearer [REDACTED:bearer-token] in the header.",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bearer-authentication-prose-untouched",
			in:         "Basic authentication is required; bearer authentication is optional.",
			want:       "Basic authentication is required; bearer authentication is optional.",
			wantCounts: map[Type]int{},
		},
		{
			name:       "jwt-in-bearer-header-outranks-bearer",
			in:         "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJDT1JQVVMtZmFrZSJ9.CORPUSfakeSignature000000000000",
			want:       "Authorization: Bearer [REDACTED:jwt]",
			wantCounts: map[Type]int{TypeJWT: 1},
		},
		{
			name:       "basic-auth-header",
			in:         "Authorization: Basic Y29ycHVzOnNlY3JldA==",
			want:       "Authorization: Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "curl-basic-auth-header",
			in:         `curl -H "Authorization: Basic Y29ycHVzOnNlY3JldA==" https://api.example.com/items`,
			want:       `curl -H "Authorization: Basic [REDACTED:basic-auth]" https://api.example.com/items`,
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "curl-user-flag",
			in:         "curl -u deploy:CORPUSpass99 https://api.example.com/deploy",
			want:       "curl -u [REDACTED:credential] https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "curl-user-flag-equals",
			in:         "curl --user=deploy:CORPUSpass99 https://api.example.com/deploy",
			want:       "curl --user=[REDACTED:credential] https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "postgres-uri",
			in:         "db is postgres://svc_app:CORPUSpass@db.corp.internal:5432/app?sslmode=require now",
			want:       "db is [REDACTED:connection-string] now",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "postgres-uri-trailing-period",
			in:         "Connect to postgres://localhost:5432/app.",
			want:       "Connect to [REDACTED:connection-string].",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "mysql-uri-in-env",
			in:         "DATABASE_URL=mysql://root:CORPUSpass@db01.internal:3306/orders",
			want:       "DATABASE_URL=[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "mongodb-srv-uri",
			in:         "mongodb+srv://app:CORPUSpass@cluster0.example.net/appdb?retryWrites=true",
			want:       "[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "redis-uri",
			in:         "redis://:CORPUSpass@redis.internal:6379/0",
			want:       "[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "jdbc-uri",
			in:         "jdbc:postgresql://db.internal:5432/app?user=svc&password=CORPUSpass",
			want:       "[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "ado-key-value-connection-string",
			in:         "Server=db01.corp.internal;Database=Orders;User Id=svc_app;Password=CORPUSpass99; timeout=30",
			want:       "[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "key-value-without-password-not-connection-string",
			in:         "Server=db01;Database=Orders;Timeout=30",
			want:       "Server=db01;Database=Orders;Timeout=30",
			wantCounts: map[Type]int{},
		},
		{
			name:       "credentialed-https-url",
			in:         "clone https://deploy:CORPUSpass@git.example.com/org/repo.git now",
			want:       "clone [REDACTED:credentialed-url] now",
			wantCounts: map[Type]int{TypeCredentialedURL: 1},
		},
		{
			name:       "credentialed-url-with-provider-token-outranks-api-key",
			in:         "https://x-access-token:ghp_CORPUSfake0000000000000000000000000000@github.com/org/repo.git",
			want:       "[REDACTED:credentialed-url]",
			wantCounts: map[Type]int{TypeCredentialedURL: 1},
		},
		{
			name:       "ftp-credentialed-url",
			in:         "ftp://backup:CORPUSpass@files.internal/backups",
			want:       "[REDACTED:credentialed-url]",
			wantCounts: map[Type]int{TypeCredentialedURL: 1},
		},
		{
			name:       "private-key-block",
			in:         "key:\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAfake\nCORPUSfakeKeyBody000000\n-----END RSA PRIVATE KEY-----\ndone",
			want:       "key:\n[REDACTED:private-key]\ndone",
			wantCounts: map[Type]int{TypePrivateKey: 1},
		},
		{
			name:       "pgp-private-key-block",
			in:         "-----BEGIN PGP PRIVATE KEY BLOCK-----\nCORPUSfakePgpBody\n-----END PGP PRIVATE KEY BLOCK-----",
			want:       "[REDACTED:private-key]",
			wantCounts: map[Type]int{TypePrivateKey: 1},
		},
		{
			name:       "password-natural-phrase",
			in:         "The password is CORPUS-pass-4821 for the staging login.",
			want:       "The password is [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "password-quoted-env",
			in:         `PASSWORD="CORPUS pass with spaces 7f3a"`,
			want:       `PASSWORD="[REDACTED:password]"`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "passphrase-phrase",
			in:         "my passphrase is CORPUSphrase99 for the synthetic key",
			want:       "my passphrase is [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "json-password-and-host",
			in:         `{"database": {"password": "CORPUSpassJson99", "host": "db.corp.internal"}}`,
			want:       `{"database": {"password": "[REDACTED:password]", "host": "[REDACTED:hostname]"}}`,
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "yaml-config",
			in:         "database:\n  host: db.corp.internal\n  username: svc_app\n  password: CORPUSpassYaml99\n  ssl: true\n",
			want:       "database:\n  host: [REDACTED:hostname]\n  username: [REDACTED:username]\n  password: [REDACTED:password]\n  ssl: true\n",
			wantCounts: map[Type]int{TypeHostname: 1, TypeUsername: 1, TypePassword: 1},
		},
		{
			name:       "bare-env-pwd-is-not-password",
			in:         "PWD=/home/corpus/app\nPASSWORD=CORPUSpassEnv99\n",
			want:       "PWD=/home/corpus/app\nPASSWORD=[REDACTED:password]\n",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "shell-export-env",
			in:         "export API_KEY=CORPUSenvApiKey12345\nexport GITHUB_TOKEN=ghp_CORPUSfake0000000000000000000000000000\n",
			want:       "export API_KEY=[REDACTED:api-key]\nexport GITHUB_TOKEN=[REDACTED:api-key]\n",
			wantCounts: map[Type]int{TypeAPIKey: 2},
		},
		{
			name:       "aws-secret-access-key-context",
			in:         "AWS_SECRET_ACCESS_KEY=CORPUSfakeAwsSecret0000000000000000000000",
			want:       "AWS_SECRET_ACCESS_KEY=[REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "natural-secret-and-token-phrases",
			in:         "The secret is CORPUSsecretValue12345.\nmy token is CORPUSphraseValue67890.",
			want:       "The secret is [REDACTED:secret].\nmy token is [REDACTED:token].",
			wantCounts: map[Type]int{TypeSecret: 1, TypeToken: 1},
		},
		{
			name:       "api-key-phrase-with-opaque-value",
			in:         "The API key is CORPUSphraseApiKey12345 for the synthetic endpoint.",
			want:       "The API key is [REDACTED:api-key].",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "query-param-api-key",
			in:         "GET https://api.example.com/v1?api_key=CORPUSqueryKey12345&page=2",
			want:       "GET https://api.example.com/v1?api_key=[REDACTED:api-key]&page=2",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "x-api-key-header",
			in:         `curl -H "X-API-Key: CORPUSheaderkey1234567890abcdef" https://api.example.com/data`,
			want:       `curl -H "X-API-Key: [REDACTED:api-key]" https://api.example.com/data`,
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "cookie-header",
			in:         "Cookie: session=CORPUSsession1234567890abcdef; theme=dark",
			want:       "Cookie: [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "authorization-raw-token",
			in:         "Authorization: CORPUSrawAuthToken1234567890abcd",
			want:       "Authorization: [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "username-natural-phrase",
			in:         "The username is svc_deploy_corpus for the synthetic staging box.",
			want:       "The username is [REDACTED:username] for the synthetic staging box.",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "username-env-assignments",
			in:         "DEPLOY_USER=corpusdeploy\nSSH_LOGIN=corpusadmin\n",
			want:       "DEPLOY_USER=[REDACTED:username]\nSSH_LOGIN=[REDACTED:username]\n",
			wantCounts: map[Type]int{TypeUsername: 2},
		},
		{
			name:       "username-json-camel-and-snake",
			in:         `{"userName": "corpususer", "db_user": "corpusdbuser"}`,
			want:       `{"userName": "[REDACTED:username]", "db_user": "[REDACTED:username]"}`,
			wantCounts: map[Type]int{TypeUsername: 2},
		},
		{
			name:       "internal-hostname-internal-suffix",
			in:         "Connect to db01.corp.internal on port 5432 (synthetic example).",
			want:       "Connect to [REDACTED:hostname] on port 5432 (synthetic example).",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "internal-hostname-local-suffix",
			in:         "the synthetic cache listens at cache.svc.local:11211",
			want:       "the synthetic cache listens at [REDACTED:hostname]:11211",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "host-natural-phrase",
			in:         "The host is db-01.staging for the example deployment.",
			want:       "The host is [REDACTED:hostname] for the example deployment.",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "host-phrase-ordinary-word-untouched",
			in:         "The server is running the synthetic example job.",
			want:       "The server is running the synthetic example job.",
			wantCounts: map[Type]int{},
		},
		{
			name:       "internal-hostname-in-url",
			in:         "Open https://builds.corp.internal/job/42 for the synthetic artifacts.",
			want:       "Open https://[REDACTED:hostname]/job/42 for the synthetic artifacts.",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "private-ipv4",
			in:         "Connect to 10.24.8.15 for the synthetic staging database.",
			want:       "Connect to [REDACTED:ip-address] for the synthetic staging database.",
			wantCounts: map[Type]int{TypeIPAddress: 1},
		},
		{
			name:       "public-ip-and-url-untouched",
			in:         "See https://example.com/docs/redaction?page=2 (public DNS 8.8.8.8) for the example docs.",
			want:       "See https://example.com/docs/redaction?page=2 (public DNS 8.8.8.8) for the example docs.",
			wantCounts: map[Type]int{},
		},
		{
			name:       "unquoted-value-with-colon-and-comma-redacted-whole",
			in:         "password: CORPUSpass:part,more\nhost is db01:5432 for the synthetic example",
			want:       "password: [REDACTED:password]\nhost is [REDACTED:hostname] for the synthetic example",
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "opaque-high-entropy-token",
			in:         "bare value: Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1 from the synthetic harness",
			want:       "bare value: [REDACTED:secret] from the synthetic harness",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "opaque-high-entropy-16-char-token",
			in:         "bare value: Xk9Qm2Vr7pT4Lw8Z from the synthetic harness",
			want:       "bare value: [REDACTED:secret] from the synthetic harness",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "already-redacted-placeholders-untouched",
			in:         "Example prompt already redacted: [REDACTED:api-key] and [REDACTED:connection-string].",
			want:       "Example prompt already redacted: [REDACTED:api-key] and [REDACTED:connection-string].",
			wantCounts: map[Type]int{},
		},
		{
			// A UUID has enough entropy to be swept up by the entropy tier;
			// the amendment treats over-redacting UUIDs as acceptable loss.
			name:       "uuid-over-redacted-acceptable-loss",
			in:         "Example request id 3f2a9c4e-7b1d-4e8a-9c2f-6a0d1e3b5c7f is public.",
			want:       "Example request id [REDACTED:secret] is public.",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "ordinary-prose-untouched",
			in:         "Please refactor the modular authentication pipeline and add synthetic example tests.",
			want:       "Please refactor the modular authentication pipeline and add synthetic example tests.",
			wantCounts: map[Type]int{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if got.Counts == nil {
				t.Fatalf("Counts is nil, want non-nil map")
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}

			// Redaction must be idempotent: re-running on redacted output
			// changes nothing and inserts no additional placeholders.
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text {
				t.Fatalf("Redact is not idempotent:\n first: %q\nsecond: %q", got.Text, again.Text)
			}
			if again.Total() != 0 {
				t.Fatalf("second pass inserted %d placeholders (%v), want 0", again.Total(), again.Counts)
			}
		})
	}
}

func TestRedactPhraseConnectorShapes(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "phrase-is-colon-after",
			in:         "The password is: CORPUSpass99 for the synthetic test.",
			want:       "The password is: [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-is-space-colon-after",
			in:         "The password is : CORPUSpass99 for the synthetic test.",
			want:       "The password is : [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-password-for-label-is",
			in:         "The password for the staging DB is CORPUSpass99 for the synthetic test.",
			want:       "The password for the staging DB is [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-password-to-label-is-colon",
			in:         "password to the shared vault is: CORPUSpass99 (synthetic example)",
			want:       "password to the shared vault is: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-password-for-label-colon",
			in:         "password for DB: CORPUSpass99 (synthetic example)",
			want:       "password for DB: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-api-key-for-label-is",
			in:         "The API key for the billing service is CORPUSapiKey99 for the synthetic test.",
			want:       "The API key for the billing service is [REDACTED:api-key].",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "phrase-client-secret-is-colon",
			in:         "The client secret is: synthclient9 for the synthetic test.",
			want:       "The client secret is: [REDACTED:secret].",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "phrase-token-is-space-colon",
			in:         "The token is : CORPUStoken99 for the synthetic test.",
			want:       "The token is : [REDACTED:token].",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "phrase-username-is-colon",
			in:         "The username is: corpususer1 for the synthetic test.",
			want:       "The username is: [REDACTED:username] for the synthetic test.",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-credential-is-space-colon",
			in:         "The credential is : CORPUScred99 for the synthetic test.",
			want:       "The credential is : [REDACTED:credential].",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "phrase-host-is-colon",
			in:         "The host is: db-01.staging for the synthetic test.",
			want:       "The host is: [REDACTED:hostname] for the synthetic test.",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "phrase-parenthesized-value",
			in:         "The password is (CORPUSpass99) for the synthetic test.",
			want:       "The password is ([REDACTED:password]) for the synthetic test.",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-quoted-parenthesized-value",
			in:         "The password is (\"CORPUSpass99\") for the synthetic test.",
			want:       "The password is (\"[REDACTED:password]\") for the synthetic test.",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-parenthesized-multiword-value",
			in:         "my token is (CORPUS token multi) for the synthetic test.",
			want:       "my token is ([REDACTED:token]) for the synthetic test.",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "assignment-after-non-sensitive-key-password",
			in:         "config: password = CORPUSpass99",
			want:       "config: password = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "assignment-after-non-sensitive-key-token",
			in:         "note: token=CORPUStoken99",
			want:       "note: token=[REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "assignment-after-non-sensitive-key-username",
			in:         "note: username=corpususer1",
			want:       "note: username=[REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "go-short-declaration",
			in:         "password := CORPUSpass99",
			want:       "password := [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "arrow-assignment",
			in:         "api_key -> CORPUSapiKey99",
			want:       "api_key -> [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "fat-arrow-assignment",
			in:         "token => CORPUStoken99",
			want:       "token => [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "sql-password-clause",
			in:         "CREATE USER app WITH PASSWORD 'CORPUSpass99';",
			want:       "CREATE USER app WITH PASSWORD '[REDACTED:password]';",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "sql-identified-by-clause",
			in:         "ALTER USER app IDENTIFIED BY \"CORPUSpass99\";",
			want:       "ALTER USER app IDENTIFIED BY \"[REDACTED:password]\";",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "curl-attached-short-user-flag",
			in:         "curl -udeploy:CORPUSpass99 https://api.example.com/deploy",
			want:       "curl -u[REDACTED:credential] https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "curl-attached-quoted-user-flag",
			in:         "curl -u'deploy:CORPUSpass99' https://api.example.com/deploy",
			want:       "curl -u'[REDACTED:credential]' https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "curl-user-flag-equals-quoted",
			in:         "curl --user='deploy:CORPUSpass99' https://api.example.com/deploy",
			want:       "curl --user='[REDACTED:credential]' https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "curl-user-agent-flag-not-credential",
			in:         "curl --user-agent foo https://api.example.com/deploy (synthetic example)",
			want:       "curl --user-agent foo https://api.example.com/deploy (synthetic example)",
			wantCounts: map[Type]int{},
		},
		{
			name:       "credentialed-url-empty-username",
			in:         "https://:CORPUSpass99@deploy.example.com/app",
			want:       "[REDACTED:credentialed-url]",
			wantCounts: map[Type]int{TypeCredentialedURL: 1},
		},
		{
			name:       "credentialed-url-token-only-userinfo",
			in:         "https://CORPUSshorttoken@files.example.org/repo.git",
			want:       "[REDACTED:credentialed-url]",
			wantCounts: map[Type]int{TypeCredentialedURL: 1},
		},
		{
			name:       "concatenated-pgpassword",
			in:         "PGPASSWORD=CORPUSpass99",
			want:       "PGPASSWORD=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "concatenated-pguser",
			in:         "PGUSER=corpususer1",
			want:       "PGUSER=[REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "concatenated-dbpassword",
			in:         "DBPASSWORD=CORPUSpass99",
			want:       "DBPASSWORD=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "concatenated-dbhost",
			in:         "DBHOST=db.internal",
			want:       "DBHOST=[REDACTED:hostname]",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "concatenated-secretkey",
			in:         "SECRETKEY=CORPUSsecret99",
			want:       "SECRETKEY=[REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "concatenated-clientsecret",
			in:         "CLIENTSECRET=CORPUSclientSecret99",
			want:       "CLIENTSECRET=[REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "json-quoted-authorization",
			in:         "Example JSON: {\"authorization\": \"shortCORPUStoken\"}",
			want:       "Example JSON: {\"authorization\": \"[REDACTED:token]\"}",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "escaped-quote-in-quoted-env-value",
			in:         `PASSWORD="CORPUSpre\"CORPUStail"`,
			want:       `PASSWORD="[REDACTED:password]"`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "escaped-quote-in-quoted-config-value",
			in:         `password: "CORPUSpre\"CORPUStail"`,
			want:       `password: "[REDACTED:password]"`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "newline-after-key",
			in:         "password:\n  CORPUSpass99\nhost: db.internal\n",
			want:       "password:\n  [REDACTED:password]\nhost: [REDACTED:hostname]\n",
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "yaml-block-scalar",
			in:         "password: |\n  CORPUSpass99\n  CORPUStail99\nhost: db.internal\n",
			want:       "password: |\n  [REDACTED:password]\nhost: [REDACTED:hostname]\n",
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "numeric-json-values",
			in:         "Example JSON: {\"password\": 4728103, \"username\": 884201}",
			want:       "Example JSON: {\"password\": [REDACTED:password], \"username\": [REDACTED:username]}",
			wantCounts: map[Type]int{TypePassword: 1, TypeUsername: 1},
		},
		{
			name:       "xml-sensitive-elements",
			in:         "Synthetic XML: <config><password>CORPUSpass99</password><host>db.internal</host></config>",
			want:       "Synthetic XML: <config><password>[REDACTED:password]</password><host>[REDACTED:hostname]</host></config>",
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "yaml-name-value-list-split",
			in:         "- name: DB_PASSWORD\n  value: CORPUSpass99\n- name: DB_HOST\n  value: db.internal\n",
			want:       "- name: DB_PASSWORD\n  value: [REDACTED:password]\n- name: DB_HOST\n  value: [REDACTED:hostname]\n",
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "username-user-is-phrase",
			in:         "The user is corpususer1 for the synthetic test.",
			want:       "The user is [REDACTED:username] for the synthetic test.",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "username-log-in-as-phrase",
			in:         "log in as corpususer1 on the synthetic example host",
			want:       "log in as [REDACTED:username] on the synthetic example host",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "sshpass-password-flag-attached",
			in:         "sshpass -pCORPUSpass99 ssh deploy@example.com (synthetic example)",
			want:       "sshpass -p[REDACTED:password] ssh deploy@example.com (synthetic example)",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "sshpass-password-flag-separate",
			in:         "sshpass -p 'CORPUSpass99' ssh deploy@example.com (synthetic example)",
			want:       "sshpass -p '[REDACTED:password]' ssh deploy@example.com (synthetic example)",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "mysql-password-flag-attached",
			in:         "mysql -pCORPUSpass99 -h db.internal (synthetic example)",
			want:       "mysql -p[REDACTED:password] -h [REDACTED:hostname] (synthetic example)",
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "mysql-password-flag-separate",
			in:         "mysql -p 'CORPUSpass99' (synthetic example)",
			want:       "mysql -p '[REDACTED:password]' (synthetic example)",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "docker-login-password-flag",
			in:         "docker login -p CORPUSpass99 -u deploy (synthetic example)",
			want:       "docker login -p [REDACTED:password] -u deploy (synthetic example)",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "docker-login-password-stdin-not-redacted",
			in:         "docker login --password-stdin --username corpususer1 (synthetic example)",
			want:       "docker login --password-stdin --username corpususer1 (synthetic example)",
			wantCounts: map[Type]int{},
		},
		{
			name:       "npm-config-set-auth-token",
			in:         "npm config set //registry.example.com/:_authToken CORPUStoken99 (synthetic example)",
			want:       "npm config set //registry.example.com/:_authToken [REDACTED:token] (synthetic example)",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "arrow-assignment-no-spaces",
			in:         "api_key->CORPUSapiKeyArrow2",
			want:       "api_key->[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "go-short-declaration-no-spaces",
			in:         "password:=CORPUSpass99",
			want:       "password:=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "go-short-declaration-spaced-colon-equals",
			in:         "password : = CORPUSpass99",
			want:       "password : = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "curl-quoted-user-flag-with-space",
			in:         "curl -u'deploy:CORPUS pass spaced' https://api.example.com/deploy",
			want:       "curl -u'[REDACTED:credential]' https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "mysql-password-flag-quoted-with-space",
			in:         "mysql -p 'CORPUS pass spaced' (synthetic example)",
			want:       "mysql -p '[REDACTED:password]' (synthetic example)",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "sshpass-password-flag-quoted-with-space",
			in:         "sshpass -p 'CORPUS pass spaced' ssh deploy@example.com (synthetic example)",
			want:       "sshpass -p '[REDACTED:password]' ssh deploy@example.com (synthetic example)",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "yaml-block-scalar-with-comment",
			in:         "password: | # synthetic example\n  CORPUSpass99\nhost: db.internal\n",
			want:       "password: | # synthetic example\n  [REDACTED:password]\nhost: [REDACTED:hostname]\n",
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "xml-sensitive-element-with-attribute",
			in:         "Synthetic XML: <password type=\"text\">CORPUSpass99</password>",
			want:       "Synthetic XML: <password type=\"text\">[REDACTED:password]</password>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "bare-short-basic-credential",
			in:         "Basic Y29ycHVz",
			want:       "Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text {
				t.Fatalf("Redact is not idempotent:\n first: %q\nsecond: %q", got.Text, again.Text)
			}
			if again.Total() != 0 {
				t.Fatalf("second pass inserted %d placeholders (%v), want 0", again.Total(), again.Counts)
			}
		})
	}
}

func TestRedactMultiwordAndComparisonShapes(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "multiword-password-phrase",
			in:         "The password is: corpuspassalpha corpuspassbeta",
			want:       "The password is: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "multiword-password-phrase-trailing-period",
			in:         "The password is: corpuspassalpha corpuspassbeta.",
			want:       "The password is: [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "multiword-client-secret-phrase",
			in:         "The client secret is corpussecalpha corpussecbeta",
			want:       "The client secret is [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "multiword-token-phrase",
			in:         "the token is corpustokalpha corpustokbeta",
			want:       "the token is [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "multiword-credential-phrase",
			in:         "The credential is corpuscredalpha corpuscredbeta",
			want:       "The credential is [REDACTED:credential]",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "multiword-api-key-phrase",
			in:         "The API key is corpuskeyalpha corpuskeybeta",
			want:       "The API key is [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "curl-provider-shaped-username-quoted",
			in:         "curl -u 'sk-CORPUSfakeCORPUSfakeCORPUSfake:synthpass91' https://api.example.com/deploy (synthetic example)",
			want:       "curl -u '[REDACTED:credential]' https://api.example.com/deploy (synthetic example)",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "curl-provider-shaped-username-attached",
			in:         "curl -usk-CORPUSfakeCORPUSfakeCORPUSfake:synthpass92 https://api.example.com/deploy",
			want:       "curl -u[REDACTED:credential] https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "comparison-equality-operator",
			in:         "if password == 'CORPUSpassEq1':",
			want:       "if password == '[REDACTED:password]':",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "comparison-strict-equality-operator",
			in:         "assert token === CORPUStokenStrict1",
			want:       "assert token === [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "comparison-not-equal-operator",
			in:         "check secret != corpussecretne1",
			want:       "check secret != [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "comparison-strict-not-equal-operator",
			in:         "check secret !== corpussecretne2",
			want:       "check secret !== [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "phrase-is-equals-connector",
			in:         "The password is = synthpassis1",
			want:       "The password is = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-is-colon-equals-connector",
			in:         "The password is: = synthpassis3",
			want:       "The password is: = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-colon-is-connector",
			in:         "password: is synthpassis2",
			want:       "password: is [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-colon-is-equals-connector",
			in:         "password: is = synthpassis4",
			want:       "password: is = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "curly-quoted-phrase-value",
			in:         "The password is: \u201cCORPUSpassCurly1\u201d for the synthetic test.",
			want:       "The password is: \u201c[REDACTED:password]\u201d for the synthetic test.",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-mixed-case-open-close-tag",
			in:         "Synthetic XML: <PASSWORD>CORPUSpassXML1</password>",
			want:       "Synthetic XML: <PASSWORD>[REDACTED:password]</password>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "yaml-comment-then-next-line-value",
			in:         "password: # synthetic comment\n  CORPUSpassComment1\n",
			want:       "password: [REDACTED:password]\n  [REDACTED:password]\n",
			wantCounts: map[Type]int{TypePassword: 2},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text {
				t.Fatalf("Redact is not idempotent:\n first: %q\nsecond: %q", got.Text, again.Text)
			}
			if again.Total() != 0 {
				t.Fatalf("second pass inserted %d placeholders (%v), want 0", again.Total(), again.Counts)
			}
		})
	}
}

func TestRedactIdempotentLongNumberedSensitiveKey(t *testing.T) {
	const key = "APP_DB_PASSWORD_PROD_2026_R8K4M2="
	if !isOpaqueSecret(key) {
		t.Fatalf("test setup: key+delimiter %q does not clear entropy thresholds; strong corpus case would not exercise the bug", key)
	}
	in := "APP_DB_PASSWORD_PROD_2026_R8K4M2=synthvalue1"
	first, err := Redact(in)
	if err != nil {
		t.Fatalf("Redact error = %v", err)
	}
	want := "APP_DB_PASSWORD_PROD_2026_R8K4M2=[REDACTED:password]"
	if first.Text != want {
		t.Fatalf("first pass = %q, want %q", first.Text, want)
	}
	if !reflect.DeepEqual(first.Counts, map[Type]int{TypePassword: 1}) {
		t.Fatalf("first pass Counts = %v, want password=1", first.Counts)
	}
	second, err := Redact(first.Text)
	if err != nil {
		t.Fatalf("second Redact error = %v", err)
	}
	if second.Text != first.Text {
		t.Fatalf("second pass changed output:\n first: %q\nsecond: %q", first.Text, second.Text)
	}
	if second.Total() != 0 {
		t.Fatalf("second pass inserted %d placeholders (%v), want 0", second.Total(), second.Counts)
	}
}

func TestRedactPhraseValueBeforeExistingPlaceholder(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "password-multiword-before-placeholder",
			in:         "The password is: corpuspassalpha corpuspassbeta [REDACTED:password]",
			want:       "The password is: [REDACTED:password] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "password-multiword-before-placeholder-redacts-trailing-prose",
			in:         "The password is: corpuspassalpha corpuspassbeta [REDACTED:password] for the synthetic test.",
			want:       "The password is: [REDACTED:password] [REDACTED:password] [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 2},
		},
		{
			name:       "token-multiword-before-placeholder",
			in:         "The token is: corpustokalpha corpustokbeta [REDACTED:token]",
			want:       "The token is: [REDACTED:token] [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "quoted-value-before-placeholder",
			in:         "The password is: \"rawsecret [REDACTED:password]\" for the synthetic test.",
			want:       "The password is: \"[REDACTED:password] [REDACTED:password]\" for the synthetic test.",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "existing-placeholder-only-value-stays-untouched",
			in:         "The password is: [REDACTED:password]",
			want:       "The password is: [REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "existing-placeholder-then-raw-trailing-prose-redacted",
			in:         "The password is: [REDACTED:password] and more synthetic context.",
			want:       "The password is: [REDACTED:password] [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestRedactOpaqueTokenBeforeExistingPlaceholder(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "space-before-placeholder",
			in:   "Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1 [REDACTED:password]",
			want: "[REDACTED:secret] [REDACTED:password]",
		},
		{
			name: "newline-before-placeholder",
			in:   "Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1\n[REDACTED:password]",
			want: "[REDACTED:secret]\n[REDACTED:password]",
		},
		{
			name: "quote-before-placeholder",
			in:   "\"Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1\" [REDACTED:password]",
			want: "\"[REDACTED:secret]\" [REDACTED:password]",
		},
		{
			name: "equals-before-placeholder",
			in:   "Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1=[REDACTED:password]",
			want: "[REDACTED:secret][REDACTED:password]",
		},
		{
			name: "angle-before-placeholder",
			in:   "<Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1> [REDACTED:password]",
			want: "<[REDACTED:secret]> [REDACTED:password]",
		},
		{
			name: "keyword-containing-opaque-token-before-equals-placeholder",
			in:   "CORPUSopaqueToken1234567890abcdef=[REDACTED:password]",
			want: "[REDACTED:secret][REDACTED:password]",
		},
		{
			name: "opaque-token-ending-key-before-equals-placeholder",
			in:   "Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1KEY=[REDACTED:password]",
			want: "[REDACTED:secret][REDACTED:password]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, map[Type]int{TypeSecret: 1}) {
				t.Fatalf("Counts = %v, want secret=1", got.Counts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestRedactPreservesLongSensitiveKeyBeforePlaceholder(t *testing.T) {
	for _, key := range []string{
		"APP_DB_PASSWORD_PROD_2026_R8K4M2=",
		"LONG_SENSITIVE_PASSWORD_2026=",
		"long_numbered_password_2026_x9k4=",
		"DB-PASSWORD-2026-X9K4=",
		"Db-Password-2026-X9K4=",
		"_API_KEY_2026_R8K4M2=",
		"_long_secret_2026_x9k4=",
		"longNumberedPassword2026=",
		"dbPassword2026X9K4=",
		"myApiKey2026X9K4=",
	} {
		if !isOpaqueSecret(key) {
			t.Fatalf("test setup: %q does not clear entropy thresholds", key)
		}
		in := key + "[REDACTED:password]"
		got, err := Redact(in)
		if err != nil {
			t.Fatalf("Redact(%q) error = %v", in, err)
		}
		if got.Text != in || got.Total() != 0 {
			t.Fatalf("idempotence guard failed for %q:\n got: %q counts=%v want unchanged", in, got.Text, got.Counts)
		}
	}
}

func TestRedactHyphenatedPhrases(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "hyphenated-password-phrase",
			in:         "db-password is: corpusdbpassalpha",
			want:       "db-password is: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "hyphenated-api-key-phrase",
			in:         "x-api-key is corpusxapikeyalpha",
			want:       "x-api-key is [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "hyphenated-secret-phrase",
			in:         "service-secret is corpussecservicealpha",
			want:       "service-secret is [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "hyphenated-username-phrase",
			in:         "service-username is corpususerhyphen1",
			want:       "service-username is [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "hyphenated-host-phrase",
			in:         "service-host is db-01.staging for the synthetic test.",
			want:       "service-host is [REDACTED:hostname] for the synthetic test.",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "hyphenated-api-key-for-label-phrase",
			in:         "x-api-key for the billing service is corpusxapikeyfor1",
			want:       "x-api-key for the billing service is [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "compound-header-placeholder-stays-untouched",
			in:         "X-API-Key: [REDACTED:api-key]",
			want:       "X-API-Key: [REDACTED:api-key]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "compound-assignment-placeholder-stays-untouched",
			in:         "db-password: [REDACTED:password]",
			want:       "db-password: [REDACTED:password]",
			wantCounts: map[Type]int{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestRedactPhraseRawValueAfterPlaceholder(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "raw-tail-only-after-placeholder",
			in:         "The password is: [REDACTED:password] corpuspassgamma corpuspassdelta.",
			want:       "The password is: [REDACTED:password] [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "raw-before-and-after-placeholder",
			in:         "The password is: corpuspassalpha corpuspassbeta [REDACTED:password] corpuspassgamma corpuspassdelta.",
			want:       "The password is: [REDACTED:password] [REDACTED:password] [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 2},
		},
		{
			name:       "quoted-raw-after-placeholder",
			in:         "The password is: \"[REDACTED:password] rawalpha rawbeta\" for the synthetic test.",
			want:       "The password is: \"[REDACTED:password] [REDACTED:password]\" for the synthetic test.",
			wantCounts: map[Type]int{TypePassword: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestClassifyKeyConcatenatedAndAuthorization(t *testing.T) {
	tests := []struct {
		key         string
		skipBarePWD bool
		wantType    Type
		wantOK      bool
	}{
		{"PGPASSWORD", true, TypePassword, true},
		{"PGUSER", true, TypeUsername, true},
		{"DBPASSWORD", true, TypePassword, true},
		{"DBHOST", true, TypeHostname, true},
		{"SECRETKEY", true, TypeSecret, true},
		{"CLIENTSECRET", true, TypeSecret, true},
		{"AUTHORIZATION", false, TypeToken, true},
		{"authorization", false, TypeToken, true},
		{"AUTHOR", false, "", false},
		{"PWD", true, "", false},
		{"pwd", false, TypePassword, true},
		{"DB_PWD", true, TypePassword, true},
	}
	for _, tt := range tests {
		gotType, gotOK := classifyKey(tt.key, tt.skipBarePWD)
		if gotType != tt.wantType || gotOK != tt.wantOK {
			t.Errorf("classifyKey(%q, %v) = (%q, %v), want (%q, %v)", tt.key, tt.skipBarePWD, gotType, gotOK, tt.wantType, tt.wantOK)
		}
	}
}

func TestRedactHashValueAndKeyStyleShapes(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "phrase-hash-value-after-colon-connector",
			in:         "The password is: #syntheticpass1",
			want:       "The password is: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-hash-space-value-after-colon-connector",
			in:         "The password is: # synthetic pass2",
			want:       "The password is: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-spaced-colon-hash-value",
			in:         "the password is : # synthetic pass3.",
			want:       "the password is : [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "hyphenated-phrase-hash-value-after-colon",
			in:         "x-api-key is: #syntheticapikey1",
			want:       "x-api-key is: [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "opaque-uppercase-token-ending-password-before-placeholder",
			in:         "ABCDEF0123456789PASSWORD=[REDACTED:password]",
			want:       "[REDACTED:secret][REDACTED:password]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "opaque-dashed-token-ending-secret-before-placeholder",
			in:         "abc-def-123456-secret=[REDACTED:password]",
			want:       "[REDACTED:secret][REDACTED:password]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "opaque-mixed-token-ending-password-before-placeholder",
			in:         "Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1Password=[REDACTED:password]",
			want:       "[REDACTED:secret][REDACTED:password]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "clean-realistic-key-assignment-stays-noop",
			in:         "APP_DB_PASSWORD_PROD=[REDACTED:password]",
			want:       "APP_DB_PASSWORD_PROD=[REDACTED:password]",
			wantCounts: map[Type]int{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestRedactOpaqueSensitiveKeyAssignmentIdempotent(t *testing.T) {
	// Ambiguous opaque token standing where a sensitive assignment key could
	// be: recall-first redacts the key prefix in the same pass as its value,
	// so a second pass is still a no-op.
	in := "ABCDEF0123456789PASSWORD=synthvalue1"
	first, err := Redact(in)
	if err != nil {
		t.Fatalf("Redact error = %v", err)
	}
	want := "[REDACTED:secret][REDACTED:password]"
	if first.Text != want {
		t.Fatalf("first pass = %q, want %q", first.Text, want)
	}
	if !reflect.DeepEqual(first.Counts, map[Type]int{TypeSecret: 1, TypePassword: 1}) {
		t.Fatalf("first Counts = %v, want secret=1 password=1", first.Counts)
	}
	second, err := Redact(first.Text)
	if err != nil {
		t.Fatalf("second Redact error = %v", err)
	}
	if second.Text != first.Text || second.Total() != 0 {
		t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", first.Text, second.Text, second.Counts)
	}
}

func TestRedactOpaqueNonSensitiveKeyAssignmentIdempotent(t *testing.T) {
	in := "A00178B002CX9YZ=001780029ABCXYZa"
	first, err := Redact(in)
	if err != nil {
		t.Fatalf("Redact error = %v", err)
	}
	want := "[REDACTED:secret][REDACTED:secret]"
	if first.Text != want {
		t.Fatalf("first pass = %q, want %q", first.Text, want)
	}
	if !reflect.DeepEqual(first.Counts, map[Type]int{TypeSecret: 2}) {
		t.Fatalf("first Counts = %v, want secret=2", first.Counts)
	}
	second, err := Redact(first.Text)
	if err != nil {
		t.Fatalf("second Redact error = %v", err)
	}
	if second.Text != first.Text || second.Total() != 0 {
		t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", first.Text, second.Text, second.Counts)
	}
}

func TestRedactHashValueAndNumberedKeyShapes(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "for-label-colon-phrase-hash-value",
			in:         "the password for the staging DB: #syntheticfor1",
			want:       "the password for the staging DB: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "to-label-colon-phrase-hash-space-value",
			in:         "password to the shared vault: # syntheticto2",
			want:       "password to the shared vault: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "api-key-for-label-colon-phrase-hash-value",
			in:         "the API key for the billing service: # synthetickeyfor1",
			want:       "the API key for the billing service: [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "equals-assignment-hash-value",
			in:         "password = #syntheticassign1",
			want:       "password = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "equals-assignment-hash-space-value",
			in:         "password = # syntheticassign2",
			want:       "password = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "env-equals-assignment-hash-value",
			in:         "PASSWORD=#syntheticenv1",
			want:       "PASSWORD=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "numbered-prefix-service-password-noop",
			in:         "SERVICE2_PASSWORD=[REDACTED:password]",
			want:       "SERVICE2_PASSWORD=[REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "numbered-prefix-version-secret-noop",
			in:         "VERSION3_SECRET=[REDACTED:secret]",
			want:       "VERSION3_SECRET=[REDACTED:secret]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "numbered-prefix-postgres-password-suffix-noop",
			in:         "POSTGRES15_PASSWORD_HASH=[REDACTED:password]",
			want:       "POSTGRES15_PASSWORD_HASH=[REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "numbered-prefix-api-key-noop",
			in:         "VERSION2_API_KEY=[REDACTED:api-key]",
			want:       "VERSION2_API_KEY=[REDACTED:api-key]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "numbered-separate-token-secret-noop",
			in:         "SERVICE_2_SECRET=[REDACTED:secret]",
			want:       "SERVICE_2_SECRET=[REDACTED:secret]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "opaque-keyword-middle-numeric-suffix-redacts",
			in:         "abcdefpassword2026=[REDACTED:password]",
			want:       "[REDACTED:secret][REDACTED:password]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "opaque-keyword-middle-digit-prefix-redacts",
			in:         "a1b2password2026=[REDACTED:password]",
			want:       "[REDACTED:secret][REDACTED:password]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "leading-punctuation-opaque-key-redacts",
			in:         "/abcdefpassword2026=[REDACTED:password]",
			want:       "/[REDACTED:secret][REDACTED:password]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "leading-punctuation-clean-structured-key-noop",
			in:         "/APP_DB_PASSWORD_PROD=[REDACTED:password]",
			want:       "/APP_DB_PASSWORD_PROD=[REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "leading-punctuation-numbered-clean-key-noop",
			in:         "/APP2_PASSWORD_PROD_2026_X9K4=[REDACTED:password]",
			want:       "/APP2_PASSWORD_PROD_2026_X9K4=[REDACTED:password]",
			wantCounts: map[Type]int{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestRedactNumberedPrefixStructuredKeysFirstPass(t *testing.T) {
	tests := []struct {
		key      string
		value    string
		wantType Type
	}{
		{"SERVICE2_PASSWORD", "synthvalue11", TypePassword},
		{"VERSION3_SECRET", "synthvalue12", TypeSecret},
		{"POSTGRES15_PASSWORD_HASH", "synthvalue13", TypePassword},
		{"VERSION2_API_KEY", "synthvalue14", TypeAPIKey},
		{"SERVICE_2_SECRET", "synthvalue15", TypeSecret},
	}
	for _, tt := range tests {
		placeholder := Placeholder(tt.wantType)
		in := tt.key + "=" + tt.value
		first, err := Redact(in)
		if err != nil {
			t.Fatalf("Redact(%q) error = %v", in, err)
		}
		want := tt.key + "=" + placeholder
		if first.Text != want {
			t.Fatalf("first pass %q = %q, want %q", in, first.Text, want)
		}
		if !reflect.DeepEqual(first.Counts, map[Type]int{tt.wantType: 1}) {
			t.Fatalf("first Counts = %v, want %s=1", first.Counts, tt.wantType)
		}
		second, err := Redact(first.Text)
		if err != nil {
			t.Fatalf("second Redact error = %v", err)
		}
		if second.Text != first.Text || second.Total() != 0 {
			t.Fatalf("not idempotent for %q:\n first: %q\nsecond: %q counts=%v", tt.key, first.Text, second.Text, second.Counts)
		}
	}
}

func TestRedactClassifierAlignedKeyStylesIdempotent(t *testing.T) {
	keys := []string{
		"password2026x9k4=",
		"dbpassword2026x9k4=",
		"mypassword2026x9k4=",
		"supersecret2026x9k4=",
		"secret2026x9k4zz=",
		"token2026x9k4abcdef=",
		"hostname2026x9k4=",
		"credential2026x9k4=",
		"username2026x9k4=",
		"apikey2026x9k4zz=",
		"auth2026x9k4abcdef=",
		"session2026x9k4abcdef=",
	}
	for _, key := range keys {
		if !isOpaqueSecret(key) {
			t.Fatalf("test setup: %q does not clear entropy thresholds", key)
		}
		in := key + "[REDACTED:password]"
		got, err := Redact(in)
		if err != nil {
			t.Fatalf("Redact(%q) error = %v", in, err)
		}
		if got.Text != in || got.Total() != 0 {
			t.Fatalf("idempotence guard failed for %q:\n got: %q counts=%v want unchanged", in, got.Text, got.Counts)
		}
		// First pass on a raw assignment must leave the realistic key prefix in
		// place and a second pass must be a no-op.
		keyNoDelim := strings.TrimSuffix(key, "=")
		first, err := Redact(keyNoDelim + "=synthvalue1")
		if err != nil {
			t.Fatalf("Redact assignment error = %v", err)
		}
		if !strings.HasPrefix(first.Text, keyNoDelim+"=") {
			t.Fatalf("first pass over-redacted realistic key %q: %q", key, first.Text)
		}
		if containsPlaceholder(first.Text[:len(keyNoDelim)+1]) {
			t.Fatalf("first pass key span contains placeholder: %q", first.Text)
		}
		second, err := Redact(first.Text)
		if err != nil {
			t.Fatalf("second Redact error = %v", err)
		}
		if second.Text != first.Text || second.Total() != 0 {
			t.Fatalf("not idempotent for key %q:\n first: %q\nsecond: %q counts=%v", key, first.Text, second.Text, second.Counts)
		}
	}
}

func TestRedactPhraseLabelAndPlaceholderShapes(t *testing.T) {
	longLabel := strings.Repeat("production", 12)
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "colon-key-hash-short-value",
			in:         "Synthetic example\npassword: #hunter7",
			want:       "Synthetic example\npassword: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "colon-key-hash-space-value",
			in:         "Synthetic example\npassword: # vault9x",
			want:       "Synthetic example\npassword: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "hyphenated-colon-key-hash-value",
			in:         "Synthetic example\ndb-password: #hunter7",
			want:       "Synthetic example\ndb-password: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "quoted-spaced-key-hash-value",
			in:         "Synthetic example\n\"db password\": #hunter7",
			want:       "Synthetic example\n\"db password\": [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "colon-key-hash-plus-next-line-value",
			in:         "Synthetic example\npassword: #hunter7\n  synthvalue17",
			want:       "Synthetic example\npassword: [REDACTED:password]\n  [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 2},
		},
		{
			name:       "non-sensitive-colon-key-hash-comment-preserved",
			in:         "database: # synthetic comment\n  value\n",
			want:       "database: # synthetic comment\n  value\n",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-for-label-equals",
			in:         "my password for prod = synthpass9",
			want:       "my password for prod = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-to-label-equals",
			in:         "password to prod = synthpass9",
			want:       "password to prod = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-username-for-label-equals",
			in:         "the username for prod = synthuser9",
			want:       "the username for prod = [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-parenthesized-label-colon",
			in:         "the password (for the DB): synthpass9",
			want:       "the password (for the DB): [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-parenthesized-label-equals",
			in:         "the password (for the DB) = synthpass9",
			want:       "the password (for the DB) = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-api-key-parenthesized-label-colon",
			in:         "the api key (for the DB): synthkey9",
			want:       "the api key (for the DB): [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "phrase-username-parenthesized-label-is",
			in:         "the username (for prod) is synthuser9",
			want:       "the username (for prod) is [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-long-label-equals",
			in:         "the password for " + longLabel + " = synthpass9",
			want:       "the password for " + longLabel + " = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "json-quoted-spaced-password-key",
			in:         `{"db password": "synthpass9"}`,
			want:       `{"db password": "[REDACTED:password]"}`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "json-quoted-spaced-api-key",
			in:         `{"api key": "synthkey9"}`,
			want:       `{"api key": "[REDACTED:api-key]"}`,
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "json-quoted-spaced-access-token",
			in:         `{"access token": "synthtok9"}`,
			want:       `{"access token": "[REDACTED:token]"}`,
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "json-quoted-spaced-client-secret",
			in:         `{"client secret": "synthsec9"}`,
			want:       `{"client secret": "[REDACTED:secret]"}`,
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "json-quoted-slash-password-key",
			in:         `{"db/password": "synthpass9"}`,
			want:       `{"db/password": "[REDACTED:password]"}`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "json-quoted-spaced-key-numeric-value",
			in:         `{"db password": 12345}`,
			want:       `{"db password": [REDACTED:password]}`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "single-quoted-spaced-key",
			in:         `'db password': 'synthpass9'`,
			want:       `'db password': '[REDACTED:password]'`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "yaml-name-value-list-spaced-password",
			in:         "name: db password\nvalue: synthpass9",
			want:       "name: db password\nvalue: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "yaml-name-value-list-spaced-api-key",
			in:         "name: API KEY\nvalue: synthkey9",
			want:       "name: API KEY\nvalue: [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "yaml-name-value-list-quoted-spaced-key",
			in:         "name: 'db password'\nvalue: synthpass9",
			want:       "name: 'db password'\nvalue: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-multiline-password-element",
			in:         "<password>\n  synthpass9\n</password>",
			want:       "<password>\n  [REDACTED:password]\n</password>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-cdata-password-element",
			in:         "<password><![CDATA[synthpass9]]></password>",
			want:       "<password><![CDATA[[REDACTED:password]]]></password>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-cdata-raw-around-placeholder",
			in:         "<password><![CDATA[rawpass9 [REDACTED:password]]]></password>",
			want:       "<password><![CDATA[[REDACTED:password] [REDACTED:password]]]></password>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-multiline-raw-around-placeholder",
			in:         "<password>\n  rawpass9 [REDACTED:password]\n</password>",
			want:       "<password>\n  [REDACTED:password] [REDACTED:password]\n</password>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-equals-label-opaque-no-nested-placeholder",
			in:         "the password for prod = Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1",
			want:       "the password for prod = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-equals-label-existing-placeholder-noop",
			in:         "the password for prod = [REDACTED:password]",
			want:       "the password for prod = [REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-equals-label-raw-after-placeholder",
			in:         "the password for prod = [REDACTED:password] synthpass9",
			want:       "the password for prod = [REDACTED:password] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-username-placeholder-label-is-raw",
			in:         "the username for [REDACTED:username] is synthuser9",
			want:       "the username for [REDACTED:username] is [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-username-placeholder-label-equals-raw",
			in:         "the username for [REDACTED:username] = rawuser9",
			want:       "the username for [REDACTED:username] = [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-username-opaque-then-raw-fixpoint",
			in:         "the username for prod = Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1 rawuser9",
			want:       "the username for prod = [REDACTED:username] [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 2},
		},
		{
			name:       "phrase-username-raw-after-placeholder",
			in:         "the username is [REDACTED:username] rawuser9",
			want:       "the username is [REDACTED:username] [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-username-raw-before-placeholder",
			in:         "the username is rawuser9 [REDACTED:username]",
			want:       "the username is [REDACTED:username] [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-username-placeholder-trailing-prose-preserved",
			in:         "the username is: [REDACTED:username] for the synthetic test.",
			want:       "the username is: [REDACTED:username] for the synthetic test.",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-password-placeholder-label-colon-raw",
			in:         "the password for [REDACTED:password]: rawpass9",
			want:       "the password for [REDACTED:password]: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "header-raw-before-placeholder",
			in:         "Authorization: rawtok9 [REDACTED:token]",
			want:       "Authorization: [REDACTED:token] [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "header-raw-after-placeholder",
			in:         "Authorization: [REDACTED:token] rawtok9",
			want:       "Authorization: [REDACTED:token] [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "header-scheme-before-placeholder-preserved",
			in:         "Authorization: Bearer [REDACTED:bearer-token]",
			want:       "Authorization: Bearer [REDACTED:bearer-token]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "assignment-raw-after-placeholder",
			in:         "password: [REDACTED:password] rawpass9",
			want:       "password: [REDACTED:password] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "assignment-raw-before-placeholder",
			in:         "password: rawpass9 [REDACTED:password]",
			want:       "password: [REDACTED:password] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "assignment-raw-both-sides-placeholder-fixpoint",
			in:         "password: raw1 [REDACTED:password] raw2",
			want:       "password: [REDACTED:password] [REDACTED:password] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 2},
		},
		{
			name:       "assignment-non-phrase-key-placeholder-run-fixpoint",
			in:         "api_key: rawalpha9 [REDACTED:api-key] rawbeta9",
			want:       "api_key: [REDACTED:api-key] [REDACTED:api-key] [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 2},
		},
		{
			name:       "quoted-assignment-raw-around-placeholder",
			in:         "password: \"rawpass9 [REDACTED:password] rawpass10\"",
			want:       "password: \"[REDACTED:password] [REDACTED:password] [REDACTED:password]\"",
			wantCounts: map[Type]int{TypePassword: 2},
		},
		{
			name:       "json-quoted-raw-around-placeholder",
			in:         `{"password": "rawpass9 [REDACTED:password]"}`,
			want:       `{"password": "[REDACTED:password] [REDACTED:password]"}`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-raw-before-placeholder",
			in:         "<password>rawpass9 [REDACTED:password]</password>",
			want:       "<password>[REDACTED:password] [REDACTED:password]</password>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "name-value-raw-after-placeholder",
			in:         "name: DB_PASSWORD\nvalue: [REDACTED:password] rawpass9",
			want:       "name: DB_PASSWORD\nvalue: [REDACTED:password] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "name-value-raw-before-placeholder",
			in:         "name: DB_PASSWORD\nvalue: rawpass9 [REDACTED:password]",
			want:       "name: DB_PASSWORD\nvalue: [REDACTED:password] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "query-param-placeholder-no-extra-redaction",
			in:         "api_key=[REDACTED:api-key]&page=2",
			want:       "api_key=[REDACTED:api-key]&page=2",
			wantCounts: map[Type]int{},
		},
		{
			name:       "numeric-json-placeholders-no-extra-redaction",
			in:         `Example JSON: {"password": [REDACTED:password], "username": [REDACTED:username]}`,
			want:       `Example JSON: {"password": [REDACTED:password], "username": [REDACTED:username]}`,
			wantCounts: map[Type]int{},
		},
		{
			name:       "curl-user-flag-placeholder-url-preserved",
			in:         "curl --user=[REDACTED:credential] https://api.example.com/deploy (synthetic example)",
			want:       "curl --user=[REDACTED:credential] https://api.example.com/deploy (synthetic example)",
			wantCounts: map[Type]int{},
		},
		{
			name:       "bare-bearer-short-lowercase-token",
			in:         "Synthetic example: bearer synthlowtoken",
			want:       "Synthetic example: bearer [REDACTED:bearer-token]",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bare-basic-short-lowercase-token",
			in:         "Synthetic example: basic synthbasictoken",
			want:       "Synthetic example: basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "bearer-basic-prose-words-preserved",
			in:         "basic authentication and bearer authentication are synthetic",
			want:       "basic authentication and bearer authentication are synthetic",
			wantCounts: map[Type]int{},
		},
		{
			name:       "structured-key-colon-style-preserved",
			in:         "SERVICE2_PASSWORD: synthvalue11",
			want:       "SERVICE2_PASSWORD: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "structured-key-spaced-equals-style-preserved",
			in:         "SERVICE2_PASSWORD = synthvalue11",
			want:       "SERVICE2_PASSWORD = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "structured-key-quoted-value-style-preserved",
			in:         "SERVICE2_PASSWORD=\"synthvalue11\"",
			want:       "SERVICE2_PASSWORD=\"[REDACTED:password]\"",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "structured-key-colon-placeholder-noop",
			in:         "SERVICE2_PASSWORD: [REDACTED:password]",
			want:       "SERVICE2_PASSWORD: [REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "structured-key-spaced-colon-placeholder-noop",
			in:         "SERVICE2_PASSWORD : [REDACTED:password]",
			want:       "SERVICE2_PASSWORD : [REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "structured-key-quoted-colon-style-preserved",
			in:         "\"SERVICE2_PASSWORD\": \"synthvalue11\"",
			want:       "\"SERVICE2_PASSWORD\": \"[REDACTED:password]\"",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "structured-key-versioned-api-key-colon-style",
			in:         "VERSION2_API_KEY: synthvalue14",
			want:       "VERSION2_API_KEY: [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "structured-key-postgres-password-colon-style",
			in:         "POSTGRES15_PASSWORD_HASH: synthvalue13",
			want:       "POSTGRES15_PASSWORD_HASH: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "link-local-ipv4-address",
			in:         "connect 169.254.10.20 now",
			want:       "connect [REDACTED:ip-address] now",
			wantCounts: map[Type]int{TypeIPAddress: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestRedactMultiwordAndBracketLabelShapes(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "assignment-unquoted-multiword-env-password",
			in:         "PASSWORD=winter meadow lantern",
			want:       "PASSWORD=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "assignment-unquoted-multiword-lower-equals-trailing-period",
			in:         "password = winter meadow lantern.",
			want:       "password = [REDACTED:password].",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "assignment-unquoted-multiword-client-secret",
			in:         "CLIENT_SECRET=winter meadow lantern",
			want:       "CLIENT_SECRET=[REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "assignment-unquoted-multiword-api-key",
			in:         "api_key=winter meadow lantern",
			want:       "api_key=[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "assignment-unquoted-multiword-access-token",
			in:         "access_token=winter meadow lantern",
			want:       "access_token=[REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "assignment-unquoted-multiword-db-password-hyphen",
			in:         "db-password=winter meadow lantern",
			want:       "db-password=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "assignment-unquoted-multiword-client-secret-underscore-colon",
			in:         "client_secret: winter meadow lantern",
			want:       "client_secret: [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "assignment-unquoted-multiword-stopwords-in-passphrase",
			in:         "PASSWORD=the quick brown fox jumps over the lazy",
			want:       "PASSWORD=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "assignment-unquoted-eight-plus-words-one-pass",
			in:         "password = meadow lantern cascade harbor timber willow granite saffron",
			want:       "password = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "assignment-unquoted-clause-separator-preserved",
			in:         "PASSWORD=wintermeadow && api key is winterapikey",
			want:       "PASSWORD=[REDACTED:password] && api key is [REDACTED:api-key]",
			wantCounts: map[Type]int{TypePassword: 1, TypeAPIKey: 1},
		},
		{
			name:       "assignment-placeholder-start-multiword-tail-one-pass",
			in:         "password: [REDACTED:password] winter meadow lantern",
			want:       "password: [REDACTED:password] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "bearer-hyphenated-short-lowercase-token",
			in:         "Synthetic example: Bearer winter-token",
			want:       "Synthetic example: Bearer [REDACTED:bearer-token]",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "basic-hyphenated-short-lowercase-token",
			in:         "Synthetic example: Basic winter-token",
			want:       "Synthetic example: Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "phrase-square-bracket-label-equals",
			in:         "the password for [the staging DB] = synthpass9",
			want:       "the password for [the staging DB] = [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-square-bracket-label-colon",
			in:         "the password for [the staging DB]: synthpass9",
			want:       "the password for [the staging DB]: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-square-bracket-label-username",
			in:         "the username for [prod] = synthuser9",
			want:       "the username for [prod] = [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-next-line-password-value",
			in:         "The password is:\nwinter7",
			want:       "The password is:\n[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-next-line-indented-password-value",
			in:         "password for prod:\n  winter7",
			want:       "password for prod:\n  [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-next-line-username-value",
			in:         "the username is:\nwinteruser9",
			want:       "the username is:\n[REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "xml-comment-sensitive-element",
			in:         "Synthetic XML: <!-- <password>winter7</password> -->",
			want:       "Synthetic XML: <!-- <password>[REDACTED:password]</password> -->",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-multiline-comment-sensitive-element",
			in:         "Synthetic XML:\n<!--\n  <password>winter7</password>\n-->",
			want:       "Synthetic XML:\n<!--\n  <password>[REDACTED:password]</password>\n-->",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "hostname-bare-token-after-placeholder",
			in:         "the host is [REDACTED:hostname] meadow",
			want:       "the host is [REDACTED:hostname] [REDACTED:hostname]",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "hostname-placeholder-trailing-prose-preserved",
			in:         "the host is [REDACTED:hostname] for the synthetic test.",
			want:       "the host is [REDACTED:hostname] for the synthetic test.",
			wantCounts: map[Type]int{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestRedactCLIAssignmentAndEdgeShapes(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		// Connection-string usernames.
		{
			name:       "connection-string-prose-prefix-user-id-no-password",
			in:         "Connect using synthetic Server=db07.example.net;User Id=synthuser9;",
			want:       "Connect using synthetic [REDACTED:connection-string];",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "connection-string-uid-without-password",
			in:         "Server=db07.example.net;uid=synthuser9;",
			want:       "[REDACTED:connection-string];",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "connection-string-prose-prefixed-password",
			in:         "Use the synthetic connection Server=db07.example.net;User Id=synthuser9;Password=synthpass9;",
			want:       "Use the synthetic connection [REDACTED:connection-string];",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "uid-assignment-username",
			in:         "Synthetic example: uid=synthuser9",
			want:       "Synthetic example: uid=[REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "user-id-assignment-username",
			in:         "Synthetic example: User Id=synthuser8",
			want:       "Synthetic example: User Id=[REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},

		// Space-separated env/CLI assignment forms.
		{
			name:       "dockerfile-env-space",
			in:         "ENV DB_PASSWORD synthpass9",
			want:       "ENV DB_PASSWORD [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "dockerfile-env-tab",
			in:         "ENV DB_PASSWORD\tsynthpass9",
			want:       "ENV DB_PASSWORD\t[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "setx-space-assignment",
			in:         "setx DB_PASSWORD synthpass9",
			want:       "setx DB_PASSWORD [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "powershell-set-space-assignment",
			in:         "set DB_PASSWORD synthpass9",
			want:       "set DB_PASSWORD [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "powershell-set-variable-name-value",
			in:         "Set-Variable -Name DB_PASSWORD -Value synthpass9",
			want:       "Set-Variable -Name DB_PASSWORD -Value [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "aws-configure-set-secret-access-key",
			in:         "aws configure set aws_secret_access_key synthpass9 --profile synth",
			want:       "aws configure set aws_secret_access_key [REDACTED:secret] --profile synth",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "aws-configure-set-access-key-id",
			in:         "aws configure set aws_access_key_id synthid9 --profile synth",
			want:       "aws configure set aws_access_key_id [REDACTED:api-key] --profile synth",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "gh-secret-set-body",
			in:         "gh secret set DB_PASSWORD --body synthpass9",
			want:       "gh secret set DB_PASSWORD --body [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "gh-secret-set-body-preserves-repo-flag",
			in:         "gh secret set API_KEY --body synthtoken9 --repo synthetic/repo",
			want:       "gh secret set API_KEY --body [REDACTED:api-key] --repo synthetic/repo",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "keytool-storepass-and-keypass",
			in:         "keytool -storepass synthpass9 -keypass synthkey9",
			want:       "keytool -storepass [REDACTED:password] -keypass [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 2},
		},
		{
			name:       "redis-cli-short-a-password",
			in:         "redis-cli -a synthpass9 get synthkey",
			want:       "redis-cli -a [REDACTED:password] get synthkey",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "redis-cli-long-pass-password",
			in:         "redis-cli --pass synthpass9 get synthkey",
			want:       "redis-cli --pass [REDACTED:password] get synthkey",
			wantCounts: map[Type]int{TypePassword: 1},
		},

		// Next-line sensitive assignment refusal for all key styles.
		{
			name:       "next-line-unquoted-sensitive-assignment-refused",
			in:         "password:\nusername=synthuser9",
			want:       "password:\nusername=[REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "next-line-single-quoted-sensitive-assignment-refused",
			in:         "password:\n'username'=synthuser9",
			want:       "password:\n'username'=[REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "next-line-double-quoted-sensitive-assignment-refused",
			in:         "password:\n\"username\"=synthuser9",
			want:       "password:\n\"username\"=[REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "next-line-placeholder-aware-assignment-preserved",
			in:         "password:\nSERVICE2_PASSWORD=[REDACTED:password]",
			want:       "password:\nSERVICE2_PASSWORD=[REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-next-line-placeholder-aware-assignment-preserved",
			in:         "The password is:\nSERVICE2_PASSWORD=[REDACTED:password]",
			want:       "The password is:\nSERVICE2_PASSWORD=[REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "next-line-different-type-sensitive-assignment",
			in:         "The password is:\nAPI_KEY=synthkey9",
			want:       "The password is:\nAPI_KEY=[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},

		// Non-multiword phrases with 8+ content tokens converge.
		{
			name:       "phrase-username-eight-tokens",
			in:         "the username is: meadow lantern cascade harbor timber willow granite saffron",
			want:       "the username is: [REDACTED:username] [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 2},
		},
		{
			name:       "phrase-host-eight-tokens",
			in:         "the host is: host01 host02 host03 host04 host05 host06 host07 host08 host09",
			want:       "the host is: [REDACTED:hostname] [REDACTED:hostname]",
			wantCounts: map[Type]int{TypeHostname: 2},
		},
		{
			name:       "phrase-user-eight-tokens",
			in:         "the user is alpha bravo charlie delta echo foxtrot golf hotel india",
			want:       "the user is [REDACTED:username] [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 2},
		},
		{
			name:       "phrase-log-in-as-eight-tokens",
			in:         "log in as user1 user2 user3 user4 user5 user6 user7 user8 user9",
			want:       "log in as [REDACTED:username] [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 2},
		},
		{
			name:       "phrase-hostname-colon-eight-tokens",
			in:         "hostname: host1 host2 host3 host4 host5 host6 host7 host8",
			want:       "hostname: [REDACTED:hostname] [REDACTED:hostname]",
			wantCounts: map[Type]int{TypeHostname: 2},
		},

		// Bounded low/contrived edges.
		{
			name:       "unclosed-quote-assignment-line-end-fallback",
			in:         "password=\"synthpass9",
			want:       "password=\"[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "unclosed-quote-next-line-fallback",
			in:         "password:\n\"synthpass9",
			want:       "password:\n\"[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "unclosed-quote-phrase-fallback",
			in:         "the password is \"synthpass9",
			want:       "the password is \"[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "unclosed-json-pair-fallback",
			in:         "{\"password\": \"synthpass9",
			want:       "{\"password\": \"[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "unclosed-bracket-phrase-label",
			in:         "the password for [the staging DB: synthpass9",
			want:       "the password for [the staging DB: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "nested-bracket-phrase-label",
			in:         "the password for [[the staging DB]]: synthpass9",
			want:       "the password for [[the staging DB]]: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-unclosed-comment-scans-rest",
			in:         "<!-- <password>synthpass9</password>",
			want:       "<!-- <password>[REDACTED:password]</password>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-missing-closing-tag-line-fallback",
			in:         "<password>synthpass9",
			want:       "<password>[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-mismatched-closing-tag-line-fallback",
			in:         "<password>synthpass9</passwd>",
			want:       "<password>[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-self-closing-sensitive-element-value-attr",
			in:         "<password value=\"synthpass9\"/>",
			want:       "<password value=\"[REDACTED:password]\"/>",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "xml-sensitive-attribute-on-non-sensitive-element",
			in:         "<config secret=\"synthpass9\"/>",
			want:       "<config secret=\"[REDACTED:secret]\"/>",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "bearer-quoted-header-token",
			in:         "Authorization: Bearer \"winter7token\"",
			want:       "Authorization: Bearer \"[REDACTED:bearer-token]\"",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bearer-quoted-bare-token",
			in:         "Bearer \"winter7token\"",
			want:       "Bearer \"[REDACTED:bearer-token]\"",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bearer-bracket-wrapped-token",
			in:         "Bearer [winter7token]",
			want:       "Bearer [REDACTED:bearer-token]",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bearer-angle-wrapped-token",
			in:         "Bearer <winter7token>",
			want:       "Bearer <[REDACTED:bearer-token]>",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bearer-bracket-placeholder-preserved",
			in:         "Bearer [REDACTED:bearer-token]",
			want:       "Bearer [REDACTED:bearer-token]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "basic-quoted-header-token",
			in:         "Authorization: Basic \"dXNlcjpwYXNz\"",
			want:       "Authorization: Basic \"[REDACTED:basic-auth]\"",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "basic-quoted-bare-token",
			in:         "Basic \"dXNlcjpwYXNz\"",
			want:       "Basic \"[REDACTED:basic-auth]\"",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "basic-bracket-wrapped-token",
			in:         "Basic [dXNlcjpwYXNz]",
			want:       "Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "basic-underscore-token",
			in:         "Basic winter_token",
			want:       "Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "basic-dot-token",
			in:         "Basic winter.token",
			want:       "Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "basic-underscore-header-token",
			in:         "Authorization: Basic winter_token",
			want:       "Authorization: Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "basic-bracket-placeholder-preserved",
			in:         "Basic [REDACTED:basic-auth]",
			want:       "Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func FuzzRedactIdempotent(f *testing.F) {
	seeds := []string{
		"the password is: alpha beta [REDACTED:password] gamma",
		"The password is: [REDACTED:password] corpuspassgamma corpuspassdelta.",
		"LONG_SENSITIVE_PASSWORD_2026=[REDACTED:password]",
		"DB-PASSWORD-2026-X9K4=[REDACTED:password]",
		"_API_KEY_2026_R8K4M2=[REDACTED:api-key]",
		"longNumberedPassword2026=[REDACTED:password]",
		"Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1=[REDACTED:password]",
		"Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1KEY=[REDACTED:password]",
		"db-password is: corpusdbpassalpha",
		"X-API-Key: [REDACTED:api-key]",
		"password: |\n  synthetic\npassword: # synthetic comment\n  value\n",
		`PASSWORD="synthetic\"tail"`,
		"curl -u 'sk-CORPUSfakeCORPUSfakeCORPUSfake:synthpass' https://example.com",
		"The password is: \"[REDACTED:password] rawtail\" for the synthetic test.",
		"password: #hunter7\n  synthvalue17",
		"the password for prod = [REDACTED:password] synthpass9",
		"{\"db password\": \"rawpass9 [REDACTED:password]\"}",
		"<password>\n  rawpass9 [REDACTED:password]\n</password>",
		"<password><![CDATA[rawpass9 [REDACTED:password]]]></password>",
		"the username is [REDACTED:username] rawuser9",
		"SERVICE2_PASSWORD: [REDACTED:password]",
		"bearer synthlowtoken",
		"PASSWORD=winter meadow lantern",
		"password = meadow lantern cascade harbor timber willow granite saffron",
		"Bearer winter-token",
		"Basic winter-token",
		"the password for [the staging DB] = synthpass9",
		"The password is:\nwinter7",
		"<!-- <password>winter7</password> -->",
		"the host is [REDACTED:hostname] meadow",
		"password: [REDACTED:password] winter meadow lantern",
		"api_key=[REDACTED:api-key]&page=2",
		"Connect using synthetic Server=db07.example.net;User Id=synthuser9;",
		"Server=db07.example.net;uid=synthuser9;",
		"Use the synthetic connection Server=db07.example.net;User Id=synthuser9;Password=synthpass9;",
		"ENV DB_PASSWORD synthpass9",
		"ENV DB_PASSWORD\tsynthpass9",
		"setx DB_PASSWORD synthpass9",
		"set DB_PASSWORD synthpass9",
		"Set-Variable -Name DB_PASSWORD -Value synthpass9",
		"aws configure set aws_secret_access_key synthpass9 --profile synth",
		"gh secret set DB_PASSWORD --body synthpass9",
		"keytool -storepass synthpass9 -keypass synthkey9",
		"redis-cli -a synthpass9 get synthkey",
		"redis-cli --pass synthpass9 get synthkey",
		"password:\nusername=synthuser9",
		"password:\n'username'=synthuser9",
		"password:\n\"username\"=synthuser9",
		"password:\nSERVICE2_PASSWORD=[REDACTED:password]",
		"The password is:\nSERVICE2_PASSWORD=[REDACTED:password]",
		"The password is:\nAPI_KEY=synthkey9",
		"the username is: meadow lantern cascade harbor timber willow granite saffron",
		"the host is: host01 host02 host03 host04 host05 host06 host07 host08 host09",
		"log in as user1 user2 user3 user4 user5 user6 user7 user8 user9",
		"hostname: host1 host2 host3 host4 host5 host6 host7 host8",
		"password=\"synthpass9",
		"password:\n\"synthpass9",
		"the password is \"synthpass9",
		"{\"password\": \"synthpass9",
		"the password for [the staging DB: synthpass9",
		"the password for [[the staging DB]]: synthpass9",
		"<!-- <password>synthpass9</password>",
		"<password>synthpass9",
		"<password>synthpass9</passwd>",
		"<password value=\"synthpass9\"/>",
		"<config secret=\"synthpass9\"/>",
		"Authorization: Bearer \"winter7token\"",
		"Bearer [winter7token]",
		"Authorization: Basic \"dXNlcjpwYXNz\"",
		"Basic winter_token",
		"Basic winter.token",
		"Bearer [REDACTED:bearer-token]",
		"Basic [REDACTED:basic-auth]",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		first, err := Redact(in)
		if err != nil {
			t.Fatalf("Redact error: %v", err)
		}
		second, err := Redact(first.Text)
		if err != nil {
			t.Fatalf("second pass error: %v", err)
		}
		if second.Text != first.Text || second.Total() != 0 {
			t.Fatalf("redaction is not idempotent (first length %d, second length %d, second placeholders %d)",
				len(first.Text), len(second.Text), second.Total())
		}
	})
}

func TestEmptyInput(t *testing.T) {
	got, err := Redact("")
	if err != nil {
		t.Fatalf("Redact(\"\") error = %v", err)
	}
	if got.Text != "" {
		t.Errorf("Text = %q, want empty", got.Text)
	}
	if got.Counts == nil || len(got.Counts) != 0 {
		t.Errorf("Counts = %v, want non-nil empty map", got.Counts)
	}
	if got.Total() != 0 || got.Summary() != "" {
		t.Errorf("Total=%d Summary=%q, want 0 and empty", got.Total(), got.Summary())
	}
}

func TestResultMetadataNeverContainsValues(t *testing.T) {
	const value = "sk-CORPUSfakekey000000000000000000000000"
	res, err := Redact("key=" + value)
	if err != nil {
		t.Fatalf("Redact error = %v", err)
	}
	if strings.Contains(res.Text, value) {
		t.Fatalf("redacted text still contains the raw value")
	}
	if strings.Contains(res.Summary(), value) || strings.Contains(res.Summary(), "CORPUS") {
		t.Fatalf("Summary leaked value data: %q", res.Summary())
	}
	if got := res.Summary(); got != "api-key=1" {
		t.Errorf("Summary = %q, want %q", got, "api-key=1")
	}
	if types := res.Types(); !reflect.DeepEqual(types, []Type{TypeAPIKey}) {
		t.Errorf("Types = %v, want [api-key]", types)
	}
	if res.Total() != 1 {
		t.Errorf("Total = %d, want 1", res.Total())
	}
}

func TestSummaryDeterministicOrder(t *testing.T) {
	res, err := Redact("PASSWORD=CORPUSpass && api key is CORPUSphraseApiKey12345")
	if err != nil {
		t.Fatalf("Redact error = %v", err)
	}
	if got := res.Summary(); got != "api-key=1, password=1" {
		t.Errorf("Summary = %q, want deterministic sorted %q", got, "api-key=1, password=1")
	}
}

func TestRedactErrorFailsSafeWithoutLeakingPanicValue(t *testing.T) {
	res, err := safeRedact(func(string) Result { panic("SECRET-PANIC-VALUE-CORPUS") }, "raw prompt CORPUS")
	if err == nil {
		t.Fatalf("safeRedact panic error = nil, want error")
	}
	if strings.Contains(err.Error(), "SECRET-PANIC-VALUE-CORPUS") {
		t.Errorf("error leaked panic value: %v", err)
	}
	if strings.Contains(err.Error(), "CORPUS") {
		t.Errorf("error leaked input: %v", err)
	}
	if res.Text != "" || res.Total() != 0 {
		t.Errorf("Result = %+v, want zero Result on error (never raw input)", res)
	}
}

func TestRedactEdgeShapeFixes(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		// Existing placeholder labels in for/to phrases stay atomic.
		{
			name:       "phrase-password-for-placeholder-label-eol",
			in:         "the password for [REDACTED:token]",
			want:       "the password for [REDACTED:token]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-secret-for-placeholder-label-eol",
			in:         "the secret for [REDACTED:token]",
			want:       "the secret for [REDACTED:token]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-token-for-placeholder-label-eol",
			in:         "the token for [REDACTED:password]",
			want:       "the token for [REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-api-key-for-placeholder-label-eol",
			in:         "the api key for [REDACTED:password]",
			want:       "the api key for [REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-username-for-placeholder-label-eol",
			in:         "the username for [REDACTED:password]",
			want:       "the username for [REDACTED:password]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-for-placeholder-label-followed-by-placeholder",
			in:         "the password for [REDACTED:token] [REDACTED:secret]",
			want:       "the password for [REDACTED:token] [REDACTED:secret]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-for-placeholder-label-prose-tail-preserved",
			in:         "the password for [REDACTED:token] and more",
			want:       "the password for [REDACTED:token] and more",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-for-placeholder-label-nested-bracket",
			in:         "the password for [[REDACTED:token]]",
			want:       "the password for [[REDACTED:token]]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-for-placeholder-label-unclosed-preserved",
			in:         "the username for [REDACTED:broken rawuser9",
			want:       "the username for [REDACTED:broken rawuser9",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-for-placeholder-label-raw-tail-password",
			in:         "the password for [REDACTED:token] synthpass9",
			want:       "the password for [REDACTED:token] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-for-placeholder-label-raw-tail-secret",
			in:         "the secret for [REDACTED:token] synthsec9",
			want:       "the secret for [REDACTED:token] [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "phrase-for-placeholder-label-raw-tail-token",
			in:         "the token for [REDACTED:password] synthtoken9",
			want:       "the token for [REDACTED:password] [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "phrase-for-placeholder-label-raw-tail-api-key",
			in:         "the api key for [REDACTED:password] synthkey9",
			want:       "the api key for [REDACTED:password] [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "phrase-username-for-placeholder-label-raw-tail",
			in:         "the username for [REDACTED:username] synthuser9",
			want:       "the username for [REDACTED:username] [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-username-for-placeholder-label-raw-tail-prose",
			in:         "the username for [REDACTED:password] synthuser9 and more",
			want:       "the username for [REDACTED:password] [REDACTED:username] and more",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-for-wrapped-placeholder-label-raw-tail",
			in:         "the password for [[REDACTED:token]] synthpass9",
			want:       "the password for [[REDACTED:token]] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-for-placeholder-label-connector-still-redacts",
			in:         "the password for [REDACTED:token] is synthpass9",
			want:       "the password for [REDACTED:token] is [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-for-placeholder-label-colon-connector-still-redacts",
			in:         "the password for [REDACTED:password]: rawpass9",
			want:       "the password for [REDACTED:password]: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "header-phrase-for-placeholder-label-preserved",
			in:         "X-Secret: the password for [REDACTED:token]",
			want:       "X-Secret: [REDACTED:secret] [REDACTED:token]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},

		// Dockerfile ENV backslash line continuations.
		{
			name:       "dockerfile-env-continuation-space",
			in:         "ENV DB_PASSWORD \\\nsynthpass9",
			want:       "ENV DB_PASSWORD \\\n[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "dockerfile-env-continuation-equals",
			in:         "ENV DB_PASSWORD=\\\nsynthpass9",
			want:       "ENV DB_PASSWORD=\\\n[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "dockerfile-env-continuation-indented-quoted",
			in:         "ENV DB_PASSWORD \\\n  \"synthpass9\"",
			want:       "ENV DB_PASSWORD \\\n  \"[REDACTED:password]\"",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "dockerfile-env-continuation-crlf",
			in:         "ENV DB_PASSWORD=\\\r\nsynthpass9",
			want:       "ENV DB_PASSWORD=\\\r\n[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "dockerfile-env-continuation-multiple-lines",
			in:         "ENV DB_PASSWORD \\\n\\\nsynthpass9",
			want:       "ENV DB_PASSWORD \\\n\\\n[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},

		// Windows setx flags and quoted variable names.
		{
			name:       "setx-machine-flag",
			in:         "setx /M DB_PASSWORD synthpass9",
			want:       "setx /M DB_PASSWORD [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "setx-host-flag",
			in:         "setx /S host DB_PASSWORD synthpass9",
			want:       "setx /S host DB_PASSWORD [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "setx-host-flag-hostname-value",
			in:         "setx /S db.internal DB_PASSWORD synthpass9",
			want:       "setx /S [REDACTED:hostname] DB_PASSWORD [REDACTED:password]",
			wantCounts: map[Type]int{TypeHostname: 1, TypePassword: 1},
		},
		{
			name:       "setx-quoted-variable",
			in:         "setx \"DB_PASSWORD\" synthpass9",
			want:       "setx \"DB_PASSWORD\" [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "setx-machine-flag-quoted-variable",
			in:         "setx /M \"DB_PASSWORD\" synthpass9",
			want:       "setx /M \"DB_PASSWORD\" [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "setx-password-flag",
			in:         "setx /P synthpass8 DB_PASSWORD synthpass9",
			want:       "setx /P [REDACTED:password] DB_PASSWORD [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 2},
		},
		{
			name:       "setx-user-flag",
			in:         "setx /U synthuser9 DB_PASSWORD synthpass9",
			want:       "setx /U [REDACTED:username] DB_PASSWORD [REDACTED:password]",
			wantCounts: map[Type]int{TypeUsername: 1, TypePassword: 1},
		},

		// PowerShell set alias flag and quoted forms.
		{
			name:       "powershell-set-name-value-flags",
			in:         "set -Name DB_PASSWORD -Value synthpass9",
			want:       "set -Name DB_PASSWORD -Value [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "powershell-set-name-value-quoted-name",
			in:         "set -Name \"DB_PASSWORD\" -Value synthpass9",
			want:       "set -Name \"DB_PASSWORD\" -Value [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "powershell-set-value-before-name",
			in:         "set -Value synthpass9 -Name DB_PASSWORD",
			want:       "set -Value [REDACTED:password] -Name DB_PASSWORD",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "powershell-set-quoted-variable",
			in:         "set \"DB_PASSWORD\" synthpass9",
			want:       "set \"DB_PASSWORD\" [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "powershell-set-single-quoted-variable",
			in:         "set 'DB_PASSWORD' synthpass9",
			want:       "set 'DB_PASSWORD' [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},

		// aws configure set option ordering.
		{
			name:       "aws-configure-set-profile-before-key",
			in:         "aws configure set --profile synth aws_secret_access_key synthpass9",
			want:       "aws configure set --profile synth aws_secret_access_key [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "aws-global-profile-before-subcommand",
			in:         "aws --profile synth configure set aws_secret_access_key synthpass9",
			want:       "aws --profile synth configure set aws_secret_access_key [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "aws-configure-profile-before-set",
			in:         "aws configure --profile synth set aws_secret_access_key synthpass9",
			want:       "aws configure --profile synth set aws_secret_access_key [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "aws-configure-set-inline-profile",
			in:         "aws configure set --profile=synth aws_secret_access_key synthpass9",
			want:       "aws configure set --profile=synth aws_secret_access_key [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "aws-configure-set-debug-boolean-before-key",
			in:         "aws configure set --debug aws_secret_access_key synthpass9",
			want:       "aws configure set --debug aws_secret_access_key [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "aws-global-region-and-profile-before-subcommand",
			in:         "aws --region us-east-1 --profile synth configure set aws_secret_access_key synthpass9",
			want:       "aws --region us-east-1 --profile synth configure set aws_secret_access_key [REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},

		// Phrase keyword gaps.
		{
			name:       "phrase-user-id",
			in:         "the user id is synthuser9",
			want:       "the user id is [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-uid",
			in:         "the uid is synthuser9",
			want:       "the uid is [REDACTED:username]",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "phrase-host-name",
			in:         "the host name is db01",
			want:       "the host name is [REDACTED:hostname]",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "phrase-server-name",
			in:         "the server name is db01",
			want:       "the server name is [REDACTED:hostname]",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "phrase-host-name-prose-preserved",
			in:         "the host name is myhost",
			want:       "the host name is myhost",
			wantCounts: map[Type]int{},
		},
		{
			name:       "phrase-passcode",
			in:         "the passcode is synthpass9",
			want:       "the passcode is [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "phrase-passcode-numeric",
			in:         "the passcode is 4482",
			want:       "the passcode is [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "passcode-assignment",
			in:         "passcode=synthpass9",
			want:       "passcode=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},

		// pw shorthand keys.
		{
			name:       "pw-equals-assignment",
			in:         "pw=synthpass9",
			want:       "pw=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "pw-colon-assignment",
			in:         "pw: synthpass9",
			want:       "pw: [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "pw-json-key",
			in:         "{\"pw\": \"synthpass9\"}",
			want:       "{\"pw\": \"[REDACTED:password]\"}",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "db-pw-assignment",
			in:         "db_pw=synthpass9",
			want:       "db_pw=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "pw-uppercase-env",
			in:         "PW=synthpass9",
			want:       "PW=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "dbpw-concatenated-key",
			in:         "dbpw=synthpass9",
			want:       "dbpw=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "pw-hash-key",
			in:         "pw_hash=synthpass9",
			want:       "pw_hash=[REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "bare-pwd-env-still-skipped",
			in:         "PWD=/home/synthetic/example",
			want:       "PWD=/home/synthetic/example",
			wantCounts: map[Type]int{},
		},

		// Remaining low edges: gh global flag, npm config set, double brackets.
		{
			name:       "gh-repo-flag-before-secret-set",
			in:         "gh --repo synthetic/repo secret set DB_PASSWORD --body synthpass9",
			want:       "gh --repo synthetic/repo secret set DB_PASSWORD --body [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "gh-short-repo-flag-before-secret-set",
			in:         "gh -R synthetic/repo secret set API_KEY --body synthtoken9 --repo synthetic/repo",
			want:       "gh -R synthetic/repo secret set API_KEY --body [REDACTED:api-key] --repo synthetic/repo",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "npm-config-set-password",
			in:         "npm config set password synthpass9",
			want:       "npm config set password [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "npm-config-set-location-flag-password",
			in:         "npm config set --location project password synthpass9",
			want:       "npm config set --location project password [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "double-bracket-assignment-placeholder-preserved",
			in:         "password: [[REDACTED:password]]",
			want:       "password: [[REDACTED:password]]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "double-bracket-equals-placeholder-preserved",
			in:         "password=[[REDACTED:password]]",
			want:       "password=[[REDACTED:password]]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "double-bracket-header-placeholder-preserved",
			in:         "Authorization: [[REDACTED:token]]",
			want:       "Authorization: [[REDACTED:token]]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "double-bracket-bearer-placeholder-preserved",
			in:         "Authorization: Bearer [[REDACTED:bearer-token]]",
			want:       "Authorization: Bearer [[REDACTED:bearer-token]]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "double-bracket-phrase-placeholder-preserved",
			in:         "the password is [[REDACTED:password]]",
			want:       "the password is [[REDACTED:password]]",
			wantCounts: map[Type]int{},
		},
		{
			name:       "double-bracket-xml-placeholder-preserved",
			in:         "<password>[[REDACTED:password]]</password>",
			want:       "<password>[[REDACTED:password]]</password>",
			wantCounts: map[Type]int{},
		},
		{
			name:       "double-bracket-json-placeholder-preserved",
			in:         "{\"password\": \"[[REDACTED:password]]\"}",
			want:       "{\"password\": \"[[REDACTED:password]]\"}",
			wantCounts: map[Type]int{},
		},
		{
			name:       "double-bracket-assignment-raw-tail",
			in:         "password: [[REDACTED:password]] synthpass9",
			want:       "password: [[REDACTED:password]] [REDACTED:password]",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "double-bracket-standalone-placeholder-preserved",
			in:         "[[REDACTED:password]]",
			want:       "[[REDACTED:password]]",
			wantCounts: map[Type]int{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text || again.Total() != 0 {
				t.Fatalf("not idempotent:\n first: %q\nsecond: %q counts=%v", got.Text, again.Text, again.Counts)
			}
		})
	}
}

func TestKnownTypeVocabulary(t *testing.T) {
	for _, typ := range knownTypes {
		if !IsKnownType(string(typ)) {
			t.Errorf("IsKnownType(%q) = false, want true", typ)
		}
		if Placeholder(typ) != "[REDACTED:"+string(typ)+"]" {
			t.Errorf("Placeholder(%q) = %q", typ, Placeholder(typ))
		}
	}
	for _, bad := range []string{"", "API-KEY", "generic-credential-uri", "REDACTED"} {
		if IsKnownType(bad) {
			t.Errorf("IsKnownType(%q) = true, want false", bad)
		}
	}
	types := KnownTypes()
	if !reflect.DeepEqual(types, knownTypes) {
		t.Errorf("KnownTypes() = %v, want %v", types, knownTypes)
	}
	types[0] = "mutated"
	if KnownTypes()[0] == "mutated" {
		t.Errorf("KnownTypes() returned a slice shared with package state")
	}
}
