// Package classify is what a routing group's classifier is told and how
// its answer is read: the prompts and Chat request bodies that ask which
// intent a message is and how hard it is (Body, EffortBody), what the
// turn before said (Before), the image it comes with made small (Thumb),
// and the answer read as an intent or a level (ReadIntent, ReadEffort,
// Verdict). Asking the model, keeping its answers and resting a
// classifier that failed are the gateway's.
package classify
