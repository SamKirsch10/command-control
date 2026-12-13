package inventory

import (
	"testing"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
)

func TestSourceValidateImage(t *testing.T) {
	base := func(kind, img string) Source {
		s := Source{Runtime: jobs.RuntimeContainer, Pull: jobs.PullMissing, Image: img}
		if kind == store.InventoryAnsibleFile {
			s.Repository = "infra"
			s.Path = "hosts.ini"
		} else {
			s.Plugin = "amazon.aws.aws_ec2"
		}
		return s
	}

	for _, kind := range []string{store.InventoryAnsibleFile, store.InventoryAnsiblePlugin} {
		if probs := base(kind, "ghcr.io/samkirsch10/command-control-ee:latest").Validate(kind, "source"); len(probs) != 0 {
			t.Errorf("%s valid image: got %+v", kind, probs)
		}
		for _, bad := range []string{"--env-file=/etc/passwd", "-v", "--volume=/:/host", "img\nnewline", "img space"} {
			probs := base(kind, bad).Validate(kind, "source")
			found := false
			for _, p := range probs {
				if p.Path == "source.image" {
					found = true
				}
			}
			if !found {
				t.Errorf("%s image %q: expected source.image problem, got %+v", kind, bad, probs)
			}
		}
	}
}
