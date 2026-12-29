//go:build !windows

package changedplaces

import (
	"slices"
	"testing"
)

func TestFromCommand(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for command, want := range map[string][]string{
		"npm test":                                            {"/work"},
		"cd /code/app && npm test":                            {"/code/app"},
		"cd ~/app && git commit -m 'a b'":                     {"/home/me/app"},
		"REPO=/code/app\ncd \"$REPO\" && make":                {"/code/app"},
		"cd /code/app && git status && ls":                    nil,
		"git -C /code/app log && npm test":                    {"/work"},
		"git -C /code/app checkout -b fix":                    {"/code/app"},
		"cp /code/app/.env .env":                              {"/work/.env"},
		"cat a.txt > /code/app/b.txt":                         {"/code/app/b.txt"},
		"rg x /code/app 2>/dev/null | head -5":                nil,
		"sed -n 1,5p /code/app/a":                             nil,
		"sed -i s/a/b/ /code/app/a":                           {"/work/s/a/b/", "/code/app/a"},
		"npm --prefix /code/app run build":                    {"/code/app"},
		"cd \"$(git rev-parse --show-toplevel)\" && npm test": nil,
		"echo 'unterminated":                                  nil,
	} {
		if got := FromCommand(command, "/work"); !slices.Equal(got, want) {
			t.Errorf("FromCommand(%q) = %q, want %q", command, got, want)
		}
	}
}
