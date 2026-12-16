package replyread

// MagpieSays begins the line of an error told to the agent that is
// magpie's own, after the vendor's: what magpie read of the error and
// what to do, kept apart from the vendor's words so a user can copy
// those as they were said, to the vendor (@gptchan404 on X).
const MagpieSays = "\nmagpie: "

// Relooped is a try's error once its reasoning was found stuck in a
// loop before it said anything, and it was let go for the request to ask
// again (#2436).
const Relooped = "the model's reasoning was stuck in a loop before it said anything; asked again"

// Empty is what a reply that says nothing fails with.
const Empty = "an empty reply (the model answered nothing; try again)"
