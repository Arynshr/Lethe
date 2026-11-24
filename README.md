# Lethe — Distributed Model Repair & Unlearning Platform

**Lethe** is an under-development platform for orchestrating machine unlearning, model rollback, and drift-triggered model repair across distributed compute environments.

The project explores a unified approach to managing model lifecycle operations through a centralized control plane and independent execution workers.

## Core Idea

Provide a common orchestration layer that allows ML models to transition to a desired influence state through:

- **Machine Unlearning:** Remove the influence of selected training samples.
- **Model Rollback:** Restore a previously approved model version.
- **Drift-triggered Repair:** Initiate corrective workflows when model behaviour degrades.

## Architecture

Lethe follows a strict separation between orchestration and computation.

- **Control Plane:** Go (Fiber v2), responsible for APIs, job scheduling, authentication, version management, and orchestration.
- **Compute Plane:** Python-based workers responsible for training, unlearning, and model evaluation.
- **Frontend:** React, TypeScript, and Vite.
- **Database:** PostgreSQL for persistent state, job management, lineage, and audit records.
- **Artifact Storage:** Local filesystem for development, with S3-compatible storage planned for hosted deployments.

Workers communicate with the control plane through an outbound-only REST interface, allowing execution across local CPU machines and remote GPU environments.

## Initial Scope

- Distributed job orchestration and worker management.
- Dataset and model versioning with lineage tracking.
- Plugin-based unlearning strategies, initially using SISA.
- Repair validation and human-controlled approval workflows.
- Checkpointing, retries, and execution recovery.
- Evaluation of model behaviour before and after repair.

## Developer commands

Use the [Make commands guide](docs/make-commands.md) to choose the correct setup, development, test, database, or demo target. The guide documents prerequisites, state changes, and the responsibility boundary of every Make target.
