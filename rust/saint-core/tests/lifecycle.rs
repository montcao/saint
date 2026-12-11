use saint_core::lifecycle::{Action, Error, Event, Lifecycle, Observation, Outcome};

fn transition(state: &mut Lifecycle, event: Event) -> Option<saint_core::lifecycle::Command> {
    let next = state.apply(event).unwrap();
    *state = next.state;
    next.command
}

fn observe(state: &mut Lifecycle, observation: Observation) {
    transition(
        state,
        Event::Observe {
            revision: state.revision(),
            observation,
        },
    );
}

fn created(state: &mut Lifecycle) {
    let command = transition(state, Event::Create).unwrap();
    assert_eq!(command.action, Action::Create);
    transition(
        state,
        Event::Finished {
            id: command.id,
            outcome: Outcome::Terminal,
        },
    );
    observe(state, Observation::OwnedStopped);
}

#[test]
fn cancel_before_create_releases_without_effects() {
    let mut state = Lifecycle::new();
    assert!(transition(&mut state, Event::Cancel).is_none());
    assert!(!state.reservation_held());
    assert!(state.cancelled());
    assert_eq!(state.apply(Event::Create).unwrap_err(), Error::Cancelled);
}

#[test]
fn ambiguous_create_and_absence_never_release_or_retry() {
    let mut state = Lifecycle::new();
    let create = transition(&mut state, Event::Create).unwrap();
    transition(
        &mut state,
        Event::Finished {
            id: create.id,
            outcome: Outcome::Uncertain,
        },
    );
    for _ in 0..100 {
        observe(&mut state, Observation::Absent);
        assert!(transition(&mut state, Event::Reconcile).is_none());
        assert!(state.reservation_held());
    }
    assert_eq!(
        state.apply(Event::Create).unwrap_err(),
        Error::AlreadyCreated
    );
}

#[test]
fn presence_does_not_prove_create_terminal() {
    let mut state = Lifecycle::new();
    transition(&mut state, Event::Create);
    observe(&mut state, Observation::OwnedStopped);
    assert_eq!(state.apply(Event::Start).unwrap_err(), Error::Unresolved);
    transition(&mut state, Event::Cancel);
    assert!(transition(&mut state, Event::Reconcile).is_none());
    assert!(state.reservation_held());
}

#[test]
fn late_vm_after_cancel_is_stopped_then_removed_with_terminal_evidence() {
    let mut state = Lifecycle::new();
    let create = transition(&mut state, Event::Create).unwrap();
    observe(&mut state, Observation::Absent);
    transition(&mut state, Event::Cancel);
    observe(&mut state, Observation::OwnedRunning);
    let stop = transition(&mut state, Event::Reconcile).unwrap();
    assert_eq!(stop.action, Action::Stop);
    assert!(transition(&mut state, Event::Reconcile).is_none());
    transition(
        &mut state,
        Event::Finished {
            id: stop.id,
            outcome: Outcome::Terminal,
        },
    );
    observe(&mut state, Observation::OwnedStopped);
    assert!(transition(&mut state, Event::Reconcile).is_none());
    transition(
        &mut state,
        Event::Finished {
            id: create.id,
            outcome: Outcome::Terminal,
        },
    );
    observe(&mut state, Observation::OwnedStopped);
    let remove = transition(&mut state, Event::Reconcile).unwrap();
    assert_eq!(remove.action, Action::Remove);
    assert!(state.reservation_held());
    transition(
        &mut state,
        Event::Finished {
            id: remove.id,
            outcome: Outcome::Terminal,
        },
    );
    observe(&mut state, Observation::Absent);
    assert!(!state.reservation_held());
    assert!(transition(&mut state, Event::Reconcile).is_none());
}

#[test]
fn foreign_or_unknown_observation_never_authorizes_cleanup() {
    let mut state = Lifecycle::new();
    created(&mut state);
    transition(&mut state, Event::Cancel);
    for observation in [Observation::Foreign, Observation::Unknown] {
        observe(&mut state, observation);
        assert!(transition(&mut state, Event::Reconcile).is_none());
        assert!(state.reservation_held());
    }
}

#[test]
fn start_is_explicit_and_never_replayed_by_recovery() {
    let mut state = Lifecycle::new();
    created(&mut state);
    let start = transition(&mut state, Event::Start).unwrap();
    assert_eq!(start.action, Action::Start);
    assert_eq!(state.apply(Event::Start).unwrap_err(), Error::Unresolved);
    assert!(transition(&mut state, Event::Reconcile).is_none());
    transition(
        &mut state,
        Event::Finished {
            id: start.id,
            outcome: Outcome::Terminal,
        },
    );
    observe(&mut state, Observation::OwnedRunning);
    assert!(transition(&mut state, Event::Reconcile).is_none());
}

#[test]
fn command_completion_alone_does_not_confirm_stop_or_removal() {
    let mut state = Lifecycle::new();
    created(&mut state);
    observe(&mut state, Observation::OwnedRunning);
    transition(&mut state, Event::Cancel);
    let stop = transition(&mut state, Event::Reconcile).unwrap();
    transition(
        &mut state,
        Event::Finished {
            id: stop.id,
            outcome: Outcome::Terminal,
        },
    );
    assert!(transition(&mut state, Event::Reconcile).is_none());
    assert!(state.reservation_held());
    observe(&mut state, Observation::OwnedStopped);
    let remove = transition(&mut state, Event::Reconcile).unwrap();
    transition(
        &mut state,
        Event::Finished {
            id: remove.id,
            outcome: Outcome::Terminal,
        },
    );
    assert!(state.reservation_held());
}

#[test]
fn uncertain_commands_and_stale_receipts_cannot_release_resources() {
    let mut state = Lifecycle::new();
    created(&mut state);
    observe(&mut state, Observation::OwnedRunning);
    transition(&mut state, Event::Cancel);
    let stop = transition(&mut state, Event::Reconcile).unwrap();
    transition(
        &mut state,
        Event::Finished {
            id: stop.id,
            outcome: Outcome::Uncertain,
        },
    );
    observe(&mut state, Observation::Absent);
    assert!(state.reservation_held());
    assert!(transition(&mut state, Event::Reconcile).is_none());
    assert_eq!(
        state
            .apply(Event::Finished {
                id: 999,
                outcome: Outcome::Terminal
            })
            .unwrap_err(),
        Error::UnknownCommand
    );
}

#[test]
fn create_receipt_invalidates_observations_taken_before_completion() {
    let mut state = Lifecycle::new();
    let create = transition(&mut state, Event::Create).unwrap();
    observe(&mut state, Observation::Absent);
    transition(
        &mut state,
        Event::Finished {
            id: create.id,
            outcome: Outcome::Terminal,
        },
    );
    assert!(state.reservation_held());
    observe(&mut state, Observation::Absent);
    assert!(!state.reservation_held());
}

#[test]
fn unexpected_resource_before_create_is_rejected_without_state_change() {
    let state = Lifecycle::new();
    for observation in [
        Observation::OwnedRunning,
        Observation::OwnedStopped,
        Observation::Foreign,
    ] {
        assert_eq!(
            state
                .apply(Event::Observe {
                    revision: state.revision(),
                    observation
                })
                .unwrap_err(),
            Error::InvalidObservation
        );
    }
    assert!(state.reservation_held());
    assert!(!state.cancelled());
}

#[test]
fn inspect_started_before_create_completion_cannot_release_after_receipt() {
    let mut state = Lifecycle::new();
    let create = transition(&mut state, Event::Create).unwrap();
    let inspected_revision = state.revision();
    transition(
        &mut state,
        Event::Finished {
            id: create.id,
            outcome: Outcome::Terminal,
        },
    );
    assert_eq!(
        state
            .apply(Event::Observe {
                revision: inspected_revision,
                observation: Observation::Absent
            })
            .unwrap_err(),
        Error::StaleObservation
    );
    assert!(state.reservation_held());
    observe(&mut state, Observation::Absent);
    assert!(!state.reservation_held());
}

#[test]
fn no_op_recovery_keeps_revision_and_competing_observations_are_rejected() {
    let mut state = Lifecycle::new();
    let revision = state.revision();
    transition(&mut state, Event::Reconcile);
    assert_eq!(state.revision(), revision);
    observe(&mut state, Observation::Unknown);
    assert_eq!(
        state
            .apply(Event::Observe {
                revision,
                observation: Observation::Absent
            })
            .unwrap_err(),
        Error::StaleObservation
    );
}
