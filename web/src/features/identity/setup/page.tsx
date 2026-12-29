import type { ReactElement } from "react";
import { userMessage } from "@/api/problem";
import { RequestError } from "@/components/request-error";
import { SignedOutPage } from "@/components/signed-out-page";
import { Button } from "@/components/ui/button";
import { SetupForm } from "./form";
import { useSetup } from "./gate";

/**
 * SetupPage shows how to give the server a setup token, then the form that
 * creates the first administrator with it. SetupGate shows this page only
 * while setup is not done, and handles a first status read that fails.
 */
export function SetupPage(): ReactElement {
  const { status, attempt, complete } = useSetup();
  const current = status.data?.data.status;
  // A later recheck that fails keeps the page and says so.
  const recheckFailed = status.isError && (
    <RequestError
      errors={[{ message: `Could not check setup status. ${userMessage(status.error)}` }]}
      requestId={status.error.requestId}
    />
  );

  if (current === "unconfigured")
    return (
      <SignedOutPage
        title="Configure a setup token"
        lead="The server needs one before anyone can set up amplop."
        step="unconfigured"
      >
        <p>
          Set <code className="break-all">AMPLOP_SETUP_TOKEN</code> on the server to a random token
          of at least 32 characters, then restart the server.
        </p>
        <p>
          Generate a token with{" "}
          {/* On one line with its full stop, and broken only where that does
              not fit, e.g. on a phone with large text; never after the hyphen
              of -base64, which would read as another command. */}
          <span className="inline-block max-w-full">
            <code>
              openssl rand <span className="whitespace-nowrap">-base64</span> 32
            </code>
            .
          </span>{" "}
          Keep it for the next step.
        </p>
        <Button
          isPending={status.isFetching}
          working="Checking..."
          onPress={() => void status.refetch()}
        >
          Check setup status
        </Button>
        {recheckFailed}
      </SignedOutPage>
    );

  return (
    <SignedOutPage
      title="Set up amplop"
      lead="Create the first administrator with the server's setup token."
      step="open"
    >
      {recheckFailed}
      <SetupForm onAttempt={attempt} onDone={complete} />
    </SignedOutPage>
  );
}
