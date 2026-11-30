// Package pipelinetest holds the fixtures the root package's two test packages share: the hook
// tests beside its export_test.go and the rest under test/. Each capability has its model and
// served names, a configuration over an aitest endpoint, the inputs it reads, and the checks of
// its requests and inferences; [Collect] gathers a run's results into an [Outcome], failing the
// test where their order breaks the run's contract.
//
// It builds untagged, so the unit tier proves it, and no released file imports it.
//
// The package exports:
//
//   - [NewClient], [NewBounds], and [NewPipeline], which build a go-ai client, bounds, and a
//     pipeline, failing the test on an error
//   - [RunConfig], a configuration that embeds alone, its model [EmbeddingModel], served as
//     [EmbeddingServed], of [Dimensions], and [EmbedAll], [VectorOf], and [Runes], how the test
//     endpoint embeds and counts
//   - [InputPart], [ChildPart], [TextStage], [PDFPart], and [PDFStage], the parts and stages a
//     run reads; [OutputInput], [MetadataInput], and [Seq], its inputs; [PlainText] and
//     [Markdown], its texts
//   - [Collect], which gathers a run into an [Outcome], whose [Outcome.Chunks] are each a
//     [Placed]; [Derivation], the echoed inputs a result derives from; [RunJob], a run in the
//     background; [Receive], a wait bounded by [Failsafe]; and [CheckCounts], a check of a run's
//     counts
//   - [ExtractConfig], [Extracting], [Documenting], [TheExtract], [ExtractSchema],
//     [ExtractPieces], and the model constants from [ExtractModel] to [ExtractName], an
//     extraction; [CheckExtractRequest], [Extractions], [Deltas], [ChatRequests],
//     [CheckExtractionCounts], and [TheDocument], its checks
//   - [VisionConfig], [ImageInput], [ImageBytes], [ImageType], [Description], and the model
//     constants from [VisionModel] to [VisionTokens], a description; [CheckVisionRequest],
//     [OneInference], and [VisionInferences], its checks
//   - [LayerConfig], [ServeLayers] and its [LayerEndpoint], [LayerText], [LayerImage],
//     [LayerMeta], [LayerThreshold], and [AboveLayer], a page whose text layer skips its image
//   - [TranscriptionConfig], [SpeakerOf] and its [Speaker], [Win], [WindowInput], [AudioPart],
//     [AudioStage], [Said0], and the model constants from [TranscriptionModel] to
//     [TranscriptionLang], a transcription; [JoinedAt], [Transcript], and [CheckTranscript], its
//     checks
//   - [Bodies], [Sampling], and [CheckSampling], a request's Native members
//   - [BoundEndpoint], [BoundedRoute], [BoundConfig], and [BoundInput], requests held at a bound
//   - [GoldenKeys], each a [GoldenKey], and [SHA], the cache keys the golden file pins
package pipelinetest
