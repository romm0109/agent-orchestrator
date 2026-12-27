package domain

import (
	"strings"
	"testing"
)

func TestDockerSetupCannotReachTheComputer(t *testing.T) {
	const service = `{"name":"db","image":"postgres:16","port":5432`
	for name, test := range map[string]struct{ body, want string }{
		"plain":                   {`"services":[` + service + `}],"folders":["web/node_modules"]`, ""},
		"service volume":          {`"services":[` + service + `,"volumes":["/:/host"]}]`, "unknown field"},
		"privileged service":      {`"services":[` + service + `,"privileged":true}]`, "unknown field"},
		"mounts":                  {`"mounts":["/var/run/docker.sock"]`, "unknown field"},
		"docker flag as an image": {`"services":[{"name":"db","image":"--privileged","port":5432}]`, "not an image"},
		"folder outside":          {`"folders":["../other"]`, "inside the project"},
		"git folder":              {`"folders":["web/.git"]`, "inside the project"},
		"mount option in folder":  {`"folders":["a,source=/"]`, "inside the project"},
		"mount option in data":    {`"services":[` + service + `,"data":["/data,source=/"]}]`, "absolute path"},
		"apt option as a package": {`"packages":["-oDebug=1"]`, "package name"},
		"Dockerfile line in env":  {`"env":{"A":"b\nUSER 0"}`, "invalid name or value"},
		"daemon variable":         {`"env":{"AO_DATA_DIR":"/"}`, "reserved"},
		"port of the link":        {`"apps":[{"name":"web","run":"x","port":43117}]`, "cannot be used"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseDockerSetup([]byte(`{"version":1,` + test.body + `}`))
			if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
		})
	}
}
