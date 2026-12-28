control {
  name: "where-the-turn-writes-its-files-was"
  msg: "where the turn writes its files was not made: ${error}"
}

control {
  name: "the-node-stopped-while-the-turn-of"
  msg: "the node stopped while the turn of task ${task-id} ran, and the node after it settles the task"
}

control {
  name: "task-was-not-canceled-its-turn-was"
  msg: "task ${id} was not canceled: its turn was not stopped: ${error}"
}

control {
  name: "a-sendmessagerequest-carries-a-message"
  msg: "a SendMessageRequest carries a message"
}

control {
  name: "part-is-data-that-is-no-json"
  msg: "part ${i} is data that is no JSON: ${error}"
}

control {
  name: "part-carries-nothing-a-turn-reads"
  msg: "part ${i} carries nothing a turn reads"
}

control {
  name: "the-files-of-the-message-were-not"
  msg: "the files of the message were not written: ${error}"
}

control {
  name: "part-was-not-written"
  msg: "part ${i} was not written: ${error}"
}
