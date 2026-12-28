control {
  name: "failed-to-list-scheduled-jobs"
  msg: "failed to list scheduled jobs"
}

control {
  name: "handler-name-is-required"
  msg: "handler_name is required"
}

control {
  name: "interval-seconds-cannot-be-negative"
  msg: "interval_seconds cannot be negative"
}

control {
  name: "interval-seconds-must-be-positive-for-recurring"
  msg: "interval_seconds must be positive for recurring jobs (use force=true for one-time execution)"
}

control {
  name: "failed-to-create-async-job"
  msg: "failed to create async job"
}

control {
  name: "failed-to-create-force-trigger-tracking"
  msg: "failed to create force trigger tracking"
}

control {
  name: "failed-to-enqueue-force-trigger-job"
  msg: "failed to enqueue force trigger job"
}

control {
  name: "failed-to-create-scheduled-job"
  msg: "failed to create scheduled job"
}

control {
  name: "invalid-state"
  msg: "Invalid state: ${value}"
}

control {
  name: "interval-seconds-must-be-positive"
  msg: "interval_seconds must be positive"
}

control {
  name: "failed-to-update-job-interval"
  msg: "failed to update job interval"
}

control {
  name: "failed-to-get-updated-job"
  msg: "failed to get updated job"
}

control {
  name: "failed-to-delete-job"
  msg: "failed to delete job"
}
