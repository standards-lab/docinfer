// Package pipelinetest holds the fixtures the root package's two test packages share: the hook
// tests beside its export_test.go and the rest under test/. Each capability has its model and
// served names, a configuration over an aitest endpoint, the inputs it reads, and the checks of
// its requests and inferences; [Collect] gathers a run's results into an [Outcome], failing the
// test where their order breaks the run's contract.
//
// It builds untagged, so the unit tier proves it, and no released file imports it.
package pipelinetest
