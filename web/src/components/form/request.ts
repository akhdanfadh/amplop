import { useRef } from "react";
// oxlint-disable-next-line no-restricted-imports -- the form kit wraps TanStack Form.
import { revalidateLogic, type FormValidateFn, type StandardSchemaV1 } from "@tanstack/react-form";
import { faultReference, formErrors, formSummary } from "@/api/problem";
import { ApiError } from "@/api/transport";
import { useMounted } from "@/hooks/use-mounted";

/**
 * One field's error from the server: its message and the value it refused.
 */
type Refusal = { name: string; value: unknown; message: string };

/**
 * A form's values, by field name.
 */
type Values = Record<string, unknown>;

/**
 * The part of a form that send checks again.
 */
type Checkable = { validate: (cause: "change") => unknown };

/**
 * The part of a generated mutation hook's result a form request uses, e.g.
 * useCreateSession()'s.
 */
export type FormMutation<TData, TVariables> = {
  mutateAsync: (variables: TVariables) => Promise<TData>;
  error: ApiError | null;
  isIdle: boolean;
  reset: () => void;
};

/**
 * How a request a form sent ended: answered with data, refused with an
 * error (its field errors already on the form), or left behind, because
 * the form was gone when the answer came.
 */
type Sent<TData> =
  | { outcome: "done"; data: TData }
  | { outcome: "refused"; error: ApiError }
  | { outcome: "left" };

/**
 * What a form uses to send its values through one request.
 */
type FormRequest<TData, TVariables> = {
  /**
   * options returns what every form gives useAppForm: when it checks its
   * fields; the check itself, schema's issues plus each server refusal while
   * its field still holds the refused value; and that an edit clears the last
   * answer, which no longer describes the form. A form with a rule of its own
   * for a change gives it to that field's listeners: listeners beside these
   * options would replace them.
   */
  options: <TValues extends Values>(
    schema: StandardSchemaV1<TValues, unknown>,
  ) => {
    validationLogic: ReturnType<typeof revalidateLogic>;
    validators: { onDynamic: FormValidateFn<TValues> };
    listeners: { onChange: () => void };
  };
  /**
   * send sends variables, made from the form's values value, and waits for
   * the answer. A refusal's field errors go on form's fields in place of
   * earlier ones; an answer clears them. A failure that is not the
   * request's, i.e. a fault in the code, is thrown, for the crash screen.
   */
  send: (form: Checkable, value: Values, variables: TVariables) => Promise<Sent<TData>>;
  /**
   * take puts the field errors of err on form's fields, as send does, where
   * another form sent value and got err, e.g. a dialog that asked for the
   * password first. summary and reference don't change: they read mutation's
   * error, so the caller gives err there itself, as SettingsForm does.
   */
  take: (form: Checkable, value: Values, err: ApiError) => void;
  /**
   * summary returns what RequestError shows for the last failure: message
   * words its cause, then the refusals no field shows. Nothing while the
   * request has not failed.
   */
  summary: (message: (err: ApiError) => string) => { message: string }[];
  /**
   * reference is the last failure's request reference when the failure is
   * a fault, a 5xx or a lost answer, for reporting it; a refusal, e.g. a
   * wrong password, has none (DESIGN.md "Forms").
   */
  reference: string | undefined;
};

/**
 * useFormRequest returns how a form sends its values through mutation, the
 * result of a generated mutation hook, e.g. useCreateSession(). names lists
 * the form's fields: a refusal of another input stays out of them and goes
 * in the summary.
 *
 * DESIGN: a refusal is part of validation, not of TanStack Form's submit
 * errors, which a passing blur check clears. As a check it stays while the
 * field holds the value, returns if the member types that value again, and
 * blocks sending a value the server is known to refuse. A rule that spans
 * fields, e.g. a username that needs TLS, must also be in the form's schema,
 * which then refuses it first; a refusal of it clears only when its own field
 * changes.
 */
export function useFormRequest<TData, TVariables>(
  mutation: FormMutation<TData, TVariables>,
  names: readonly string[],
): FormRequest<TData, TVariables> {
  const refusals = useRef<Refusal[]>([]);
  const mounted = useMounted();
  const { mutateAsync, error, isIdle, reset } = mutation;

  // record keeps the refusals err holds, as value sent them, and checks form
  // again to show them; without err it keeps none.
  function record(form: Checkable, value: Values, err?: ApiError): void {
    const fields = err ? formErrors(err, names).fields : {};
    refusals.current = Object.entries(fields).flatMap(([name, messages]) =>
      messages.map(({ message }) => ({ name, value: value[name], message })),
    );
    // A check after the first submit runs on "change" (revalidateLogic).
    form.validate("change");
  }

  return {
    options: (schema) => ({
      validationLogic: revalidateLogic(),
      validators: {
        onDynamic: ({ value, formApi }) => {
          const fields: Record<string, { message: string }[]> = {
            ...formApi.parseValuesWithSchema(schema)?.fields,
          };
          for (const { name, value: refused, message } of refusals.current) {
            if (!Object.is(value[name], refused)) continue;
            fields[name] = [...(fields[name] ?? []), { message }];
          }
          return Object.keys(fields).length > 0 ? { fields } : undefined;
        },
      },
      listeners: {
        // An idle reset would still draw the whole form again at each key.
        onChange: () => {
          if (!isIdle) reset();
        },
      },
    }),
    send: async (form, value, variables) => {
      try {
        const data = await mutateAsync(variables);
        // A member who left while the request ran, e.g. for "Forgot
        // password?", stays where they went: the form must not act on it.
        if (!mounted()) return { outcome: "left" };
        record(form, value);
        return { outcome: "done", data };
      } catch (err) {
        if (!(err instanceof ApiError)) throw err;
        if (!mounted()) return { outcome: "left" };
        record(form, value, err);
        return { outcome: "refused", error: err };
      }
    },
    take: record,
    summary: (message) => (error ? formSummary(message(error), formErrors(error, names)) : []),
    reference: error ? faultReference(error) : undefined,
  };
}
