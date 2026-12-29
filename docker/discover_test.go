package docker

import (
	"fmt"
	"testing"

	"github.com/docker/docker/api/types"
)

func labelled(state, name, address string) types.Container {
	return types.Container{
		Names: []string{"/" + name},
		State: state,
		Labels: map[string]string{
			"mdns-proxy.enable":  "true",
			"mdns-proxy.name":    name,
			"mdns-proxy.address": address,
		},
	}
}

func TestServices(t *testing.T) {
	containers := []types.Container{
		labelled("running", "app", "http://127.0.0.1:8001"),
		// Same service name as above, e.g. left over from a redeploy: it must
		// not replace the first one or be published twice
		labelled("running", "app", "http://127.0.0.1:8002"),
		labelled("running", "blog", "http://127.0.0.1:8003"),
		labelled("exited", "old", "http://127.0.0.1:8004"),
		{Names: []string{"/plain"}, State: "running"},
	}

	var got []string
	for _, s := range services(containers) {
		got = append(got, fmt.Sprintf("%s=%s", s.Name(), s.Address()))
	}
	want := "[app=http://127.0.0.1:8001 blog=http://127.0.0.1:8003]"
	if fmt.Sprint(got) != want {
		t.Errorf("got %v, want %s", got, want)
	}
}
