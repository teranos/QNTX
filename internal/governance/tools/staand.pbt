control {
  name: "staand-market"
  msg: "The market the stand is in. Never system or default."
}

control {
  name: "staand-slug"
  msg: "The stand, by its slug."
}

control {
  name: "staand-since"
  msg: "Arrivals at or after this, in AX's words: yesterday, last monday, or an ISO stamp. Naming none is the stand's whole life."
}

control {
  name: "staand-until"
  msg: "Arrivals at or before this, said the way since is."
}

control {
  name: "staands"
  msg: "Stands: a market's public pixel, created and taken down, and what arrived at each, read as metrics, activity and visits."
}

control {
  name: "staands-list"
  msg: "List every stand of the markets you reach, with what arrived at each."
}

control {
  name: "staands-create"
  msg: "Create a stand in a market. Its pixel starts recording at /s/{market}/{slug}."
}

control {
  name: "staands-create-slug"
  msg: "The new stand's slug. No slash."
}

control {
  name: "staands-take-down"
  msg: "Take a stand down, so its pixel stops recording. What it recorded stays."
}

control {
  name: "staands-metrics"
  msg: "One stand's arrivals grouped by one dimension, most first."
}

control {
  name: "staands-metrics-type"
  msg: "What to group the arrivals by."
}

control {
  name: "staands-metrics-limit"
  msg: "How many rows at most. Naming none is one hundred."
}

control {
  name: "staands-activity"
  msg: "What happened at one stand, newest first, as rows. Naming a visit is one sitting, naming a visitor is that person, naming neither is the stand."
}

control {
  name: "staands-activity-visit"
  msg: "One sitting, by its id."
}

control {
  name: "staands-activity-visitor"
  msg: "One person, by their id."
}

control {
  name: "staands-visits"
  msg: "One stand's sittings, derived from its arrivals every time and stored nowhere."
}
