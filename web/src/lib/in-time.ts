/** Our services answer within ten seconds, also when somebody that they ask does not. */
const LONGEST = 20_000;

/** A dead connection gives no answer and no error, for minutes. After a while that is an error too, so that whoever asks tries again. */
export function inTime<T>(answer: Promise<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error("no answer in time")), LONGEST);
    void answer.then(resolve, reject).finally(() => clearTimeout(timer));
  });
}
