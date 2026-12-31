// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main_test

import (
	"os"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/format"
	"github.com/onsi/gomega/gexec"
)

var _ = Describe("Main", func() {
	It("Compiles", func() {
		_, err := gexec.Build("github.com/bborbe/github-dark-factory-watcher", "-mod=mod")
		Expect(err).NotTo(HaveOccurred())
	})

	It("accumulates the previous github api counters before the run-once push", func() {
		data, err := os.ReadFile("main.go")
		Expect(err).NotTo(HaveOccurred())
		source := string(data)

		start := strings.Index(source, "func (a *application) metricsRegisterer")
		Expect(start).To(BeNumerically(">=", 0), "metricsRegisterer not found in main.go")
		rest := source[start:]
		end := strings.Index(rest, "\n}")
		Expect(end).To(BeNumerically(">=", 0), "metricsRegisterer is not terminated")
		block := rest[:end]

		accumulate := strings.Index(block, "AccumulatePreviousGitHubAPICounters")
		pushCall := strings.Index(block, "PushContext")
		Expect(accumulate).To(BeNumerically(">=", 0),
			"the run-once push must read back the previous counters")
		Expect(pushCall).To(BeNumerically(">", accumulate),
			"the previous counters must be added before the push")
	})
})

func TestSuite(t *testing.T) {
	time.Local = time.UTC
	format.TruncatedDiff = false
	RegisterFailHandler(Fail)
	suiteConfig, reporterConfig := GinkgoConfiguration()
	suiteConfig.Timeout = 60 * time.Second
	RunSpecs(t, "Main Suite", suiteConfig, reporterConfig)
}
