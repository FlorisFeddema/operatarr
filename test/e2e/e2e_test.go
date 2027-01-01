/*
Copyright 2025 Floris Feddema.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/FlorisFeddema/operatarr/test/utils"
)

const namespace = "operatarr-system"

var _ = Describe("controller", func() {
	Context("Operator", func() {
		It("should run successfully", func() {
			const image = "example.com/operatarr:e2e"
			cluster := cmp.Or(os.Getenv("KIND_CLUSTER"), "kind")

			By("checking the dedicated kind context before making changes")
			current, err := utils.Run(exec.Command("kubectl", "config", "current-context"))
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.TrimSpace(string(current))).To(Equal("kind-" + cluster))

			By("building and loading the operator image")
			_, err = utils.Run(exec.Command("make", "e2e-image",
				fmt.Sprintf("IMG=%s", image), fmt.Sprintf("KIND_CLUSTER=%s", cluster)))
			Expect(err).NotTo(HaveOccurred())

			By("creating a fresh manager namespace")
			_, err = utils.Run(exec.Command("kubectl", "create", "namespace", namespace))
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() error {
				_, err := utils.Run(exec.Command("kubectl", "delete", "namespace", namespace, "--timeout=90s"))
				return err
			})

			By("installing CRDs and deploying the controller-manager")
			_, err = utils.Run(exec.Command("make", "install", "deploy", fmt.Sprintf("IMG=%s", image)))
			Expect(err).NotTo(HaveOccurred())

			By("waiting for the controller-manager deployment to become ready")
			_, err = utils.Run(exec.Command("kubectl", "rollout", "status",
				"deployment/operatarr-controller-manager", "-n", namespace, "--timeout=90s"))
			Expect(err).NotTo(HaveOccurred())

			By("reconciling a MediaLibrary, which requires the manager's claim permissions")
			_, err = utils.Run(exec.Command("kubectl", "create", "namespace", mediaNamespace))
			Expect(err).NotTo(HaveOccurred())
			// Registered after the manager cleanup, so it runs first while the manager can still release finalizers.
			DeferCleanup(func() error {
				_, err := utils.Run(exec.Command("kubectl", "delete", "namespace", mediaNamespace, "--timeout=90s"))
				return err
			})
			apply := exec.Command("kubectl", "apply", "-n", mediaNamespace, "-f", "-")
			apply.Stdin = strings.NewReader(mediaLibraryManifest)
			_, err = utils.Run(apply)
			Expect(err).NotTo(HaveOccurred())
			_, err = utils.Run(exec.Command("kubectl", "wait", "-n", mediaNamespace, "medialibrary/e2e-library",
				"--for=jsonpath={.status.effectivePVC}=e2e-library", "--timeout=60s"))
			Expect(err).NotTo(HaveOccurred())
			_, err = utils.Run(exec.Command("kubectl", "get", "-n", mediaNamespace, "pvc/e2e-library"))
			Expect(err).NotTo(HaveOccurred())

			By("deleting the MediaLibrary, which requires its finalizer to be released")
			_, err = utils.Run(exec.Command("kubectl", "delete", "-n", mediaNamespace,
				"medialibrary/e2e-library", "--timeout=60s"))
			Expect(err).NotTo(HaveOccurred())
		})
	})
})

const mediaNamespace = "operatarr-e2e-media"

const mediaLibraryManifest = `apiVersion: feddema.dev/v1alpha1
kind: MediaLibrary
metadata:
  name: e2e-library
spec:
  pvc:
    size: 1Gi
  access:
    sharedGroupId: 5100
`
