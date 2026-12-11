import { Component, type ErrorInfo, type ReactNode } from "react";
import {
  attemptChunkReloadOnce,
  isChunkLoadError,
} from "../lib/chunk-recovery";

type Props = {
  children: ReactNode;
  title?: string;
  reloadLabel?: string;
  retryLabel?: string;
};

type State = {
  hasError: boolean;
  message: string;
  isChunkError: boolean;
};

export class ErrorBoundary extends Component<Props, State> {
  state: State = { hasError: false, message: "", isChunkError: false };

  static getDerivedStateFromError(error: Error): State {
    return {
      hasError: true,
      message: error?.message || "Unexpected interface error",
      isChunkError: isChunkLoadError(error),
    };
  }

  componentDidCatch(error: Error, _info: ErrorInfo) {
    // Auto-recover once when a dynamic chunk hash went stale after a server restart or app update.
    if (isChunkLoadError(error)) {
      attemptChunkReloadOnce();
    }
  }

  render() {
    if (!this.state.hasError) {
      return this.props.children;
    }
    return (
      <main className="main-content" role="alert">
        <section className="panel">
          <div className="panel-heading">
            <h2>{this.props.title || "Something went wrong"}</h2>
          </div>
          <p className="agent-record-body">{this.state.message}</p>
          <div className="agent-inline">
            <button
              type="button"
              className="primary"
              onClick={() => window.location.reload()}
            >
              {this.props.reloadLabel || "Reload"}
            </button>
            <button
              type="button"
              className="secondary"
              onClick={() => {
                if (this.state.isChunkError) {
                  window.location.reload();
                  return;
                }
                this.setState({
                  hasError: false,
                  message: "",
                  isChunkError: false,
                });
              }}
            >
              {this.props.retryLabel || "Try again"}
            </button>
          </div>
        </section>
      </main>
    );
  }
}
