// Package apptest holds the fixtures internal/app's tests share for running docinfer over the
// composition [app.App] publishes: its graph and its nodes. A test builds its App with [app.New]
// and applies the fixtures to it before it runs, each an observer or a Replace on the App's
// graph; a constructor a fixture does not swap stays the production one.
//
// [Builds] records the name of every node a run's Build begins, read from the handle
// graph.Graph.Observe reports, so a test asserts which nodes a command builds from what the graph
// reports. [Halt] fails the lifecycle configuration node, which the dispatcher adds to every
// Build, so a run of a command that declares nodes fails before anything starts. [Config] gives
// the configuration node a configuration of the test's own, which reads no file and no DOCINFER_
// variable, so a test points the capabilities at go-ai's aitest endpoint without a directory.
// [Testdata] names another package's fixtures from the module's root, so a test reads them in
// place.
//
// The package exports:
//
//   - [Recorder], the events a test records, in order, and its [Recorder.Record] and
//     [Recorder.Log]
//   - [Builds], which returns a Recorder of the nodes the App's runs build
//   - [Halt], which stops the App's runs before anything starts, and [ErrHalted], what such a
//     run fails with
//   - [Config], which makes the App's runs build from a configuration the test gives
//   - [Testdata], which returns the path of another package's fixture, under its test/testdata
package apptest
