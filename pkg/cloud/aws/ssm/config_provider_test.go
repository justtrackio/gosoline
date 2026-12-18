package ssm_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/justtrackio/gosoline/pkg/application"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/cli"
	"github.com/justtrackio/gosoline/pkg/cloud/aws/ssm"
	"github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigProviderCLI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Name           string
			WithDecryption bool
		}

		assert.NoError(t, json.NewDecoder(r.Body).Decode(&input))
		assert.True(t, input.WithDecryption)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")

		var response string
		switch input.Name {
		case "/dev/shop/user":
			response = `{"Parameter":{"Value":"alice"}}`
		case "/shared/port":
			response = `{"Parameter":{"Value":"1234"}}`
		default:
			w.WriteHeader(http.StatusBadRequest)
			response = `{"__type":"ParameterNotFound"}`
		}

		_, err := fmt.Fprint(w, response)
		assert.NoError(t, err)
	}))
	defer server.Close()

	dir := t.TempDir()
	write := func(name string, contents string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))

		return path
	}
	baseYAML := `app.name: shop
app.env: dev
db.user: original
cloud.aws.ssm.clients.custom:
  endpoint: %s
  credentials: {access_key_id: test, secret_access_key: test}
`
	providerYAML := `$provider: ssm
client: custom
parameters:
  db.user: /{app.env}/{app.name}/user
  db.port: /shared/port
`
	base := write("config.yaml", fmt.Sprintf(baseYAML, server.URL))
	provider := write("config.ssm.yaml", providerYAML)
	override := write("local.yaml", "db.port: 5432")
	missing := write("missing.yaml", "$provider: ssm\nclient: custom\nparameters:\n  db.user: /missing")

	root := cli.NewCli(cli.WithAppOptions(application.WithConfigProvider("ssm", ssm.ConfigProvider)))
	root.Cmd(cli.Cmd{
		Name: "run",
		AppOptions: []application.Option{
			application.WithModuleFactory("main", func(_ context.Context, config cfg.Config, _ log.Logger) (kernel.Module, error) {
				user, err := config.GetString("db.user")
				require.NoError(t, err)
				assert.Equal(t, "alice", user)
				port, err := config.GetInt("db.port")
				require.NoError(t, err)
				assert.Equal(t, 5432, port)
				assert.False(t, config.IsSet("parameters"))
				assert.False(t, config.IsSet("client"))

				return kernel.NewModuleFunc(func(context.Context) error {
					return nil
				}), nil
			}),
		},
	})
	require.NoError(t, root.Execute(t.Context(), []string{"run", "--config", base, "-c", provider, "--config", override}))
	err := root.Execute(t.Context(), []string{"run", "-c", base, "-c", missing})
	require.ErrorContains(t, err, "missing.yaml")
	require.ErrorContains(t, err, "db.user")
	require.ErrorContains(t, err, "ParameterNotFound")
}

func TestInvalidConfigProviderSettings(t *testing.T) {
	cases := map[string]string{
		"parameters: {}":                        "non-empty mapping",
		"parameters: [bad]":                     "non-empty mapping",
		"parameters: {db: 42}":                  "must be a string",
		"parameters: {db: ''}":                  "invalid parameter name",
		"parameters: {db: '/{app.typo}/user'}":  "unknown placeholder",
		"parameters: {db..user: /user}":         "invalid dotted config key",
		"parameters: {db: /db, db.user: /user}": "conflicting config keys",
		"client: false\nparameters: {db: /db}":  "client must be",
		"typo: true\nparameters: {db: /db}":     "unknown SSM provider setting",
	}

	for document, want := range cases {
		t.Run(document, func(t *testing.T) {
			config := cfg.New(map[string]any{"app": map[string]any{"name": "shop", "env": "dev"}})
			err := config.Option([]cfg.Option{
				cfg.WithProvider("ssm", func(current cfg.Config, settings map[string]any) (map[string]any, error) {
					return ssm.ConfigProvider(t.Context(), current, log.NewLogger(), settings)
				}),
				cfg.WithConfigBytes([]byte("$provider: ssm\n"+document), "yaml"),
			}...)
			require.ErrorContains(t, err, want)
		})
	}
}
