use serde::{Deserialize, Serialize};

#[derive(Clone, Copy, Debug, Eq, PartialEq, Serialize, Deserialize)]
pub enum Action {
    Create,
    Start,
    Stop,
    Remove,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq, Serialize, Deserialize)]
pub struct Command {
    pub id: u64,
    pub action: Action,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq, Serialize, Deserialize)]
pub enum Observation {
    Unknown,
    Absent,
    OwnedRunning,
    OwnedStopped,
    Foreign,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq, Serialize, Deserialize)]
pub enum Outcome {
    Terminal,
    Uncertain,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub enum Event {
    Create,
    Start,
    Cancel,
    Observe {
        revision: u64,
        observation: Observation,
    },
    Finished {
        id: u64,
        outcome: Outcome,
    },
    Reconcile,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq, Serialize, Deserialize)]
pub enum Error {
    Cancelled,
    AlreadyCreated,
    Unresolved,
    UnknownCommand,
    InvalidObservation,
    StaleObservation,
    ExhaustedSequence,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub struct Lifecycle {
    revision: u64,
    next_id: u64,
    create: Option<u64>,
    create_terminal: bool,
    pending: Option<Command>,
    observation: Observation,
    cancelled: bool,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub struct Transition {
    pub state: Lifecycle,
    pub command: Option<Command>,
}

impl Default for Lifecycle {
    fn default() -> Self {
        Self::new()
    }
}

impl Lifecycle {
    pub fn new() -> Self {
        Self {
            revision: 0,
            next_id: 1,
            create: None,
            create_terminal: false,
            pending: None,
            observation: Observation::Unknown,
            cancelled: false,
        }
    }

    pub fn revision(&self) -> u64 {
        self.revision
    }

    pub fn cancelled(&self) -> bool {
        self.cancelled
    }

    pub fn reservation_held(&self) -> bool {
        if self.cancelled && self.create.is_none() {
            return false;
        }
        !(self.create_terminal && self.pending.is_none() && self.observation == Observation::Absent)
    }

    pub fn apply(&self, event: Event) -> Result<Transition, Error> {
        let mut state = self.clone();
        let command = match event {
            Event::Create => {
                if state.cancelled {
                    return Err(Error::Cancelled);
                }
                if state.create.is_some() {
                    return Err(Error::AlreadyCreated);
                }
                let command = state.issue(Action::Create)?;
                state.create = Some(command.id);
                Some(command)
            }
            Event::Start => {
                if state.cancelled {
                    return Err(Error::Cancelled);
                }
                if !state.create_terminal
                    || state.pending.is_some()
                    || state.observation != Observation::OwnedStopped
                {
                    return Err(Error::Unresolved);
                }
                Some(state.issue(Action::Start)?)
            }
            Event::Cancel => {
                state.cancelled = true;
                None
            }
            Event::Observe {
                revision,
                observation,
            } => {
                if revision != state.revision {
                    return Err(Error::StaleObservation);
                }
                if state.create.is_none()
                    && !matches!(observation, Observation::Unknown | Observation::Absent)
                {
                    return Err(Error::InvalidObservation);
                }
                state.observation = observation;
                None
            }
            Event::Finished { id, outcome } => {
                if state.create == Some(id) {
                    if outcome == Outcome::Terminal && !state.create_terminal {
                        state.observation = Observation::Unknown;
                        state.create_terminal = true;
                    }
                } else if state.pending.is_some_and(|command| command.id == id) {
                    if outcome == Outcome::Terminal {
                        state.pending = None;
                        state.observation = Observation::Unknown;
                    }
                } else {
                    return Err(Error::UnknownCommand);
                }
                None
            }
            Event::Reconcile => {
                if !state.cancelled || state.pending.is_some() {
                    None
                } else {
                    match state.observation {
                        Observation::OwnedRunning => Some(state.issue(Action::Stop)?),
                        Observation::OwnedStopped if state.create_terminal => {
                            Some(state.issue(Action::Remove)?)
                        }
                        _ => None,
                    }
                }
            }
        };
        if state != *self || matches!(event, Event::Observe { .. }) {
            state.revision = self
                .revision
                .checked_add(1)
                .ok_or(Error::ExhaustedSequence)?;
        }
        Ok(Transition { state, command })
    }

    fn issue(&mut self, action: Action) -> Result<Command, Error> {
        let id = self.next_id;
        self.next_id = id.checked_add(1).ok_or(Error::ExhaustedSequence)?;
        let command = Command { id, action };
        if action != Action::Create {
            self.pending = Some(command);
        }
        self.observation = Observation::Unknown;
        Ok(command)
    }
}
