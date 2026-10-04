import csv
import math
from pathlib import Path


DATASET_DIR = Path(
    "datasets/scenarios"
)

OUTPUT_DIR = Path(
    "datasets/prediction"
)

OUTPUT_DIR.mkdir(
    parents=True,
    exist_ok=True
)


SCENARIOS = {
    "stable":
        DATASET_DIR / "stable-rtt.csv",

    "gradual":
        DATASET_DIR / "gradual-rtt.csv",

    "periodic":
        DATASET_DIR / "periodic-rtt.csv",

    "bursty":
        DATASET_DIR / "bursty-rtt.csv"
}


TRAIN_RATIO = 0.70


SMA_WINDOWS = [
    3,
    5,
    10,
    15,
    20
]


EWMA_ALPHAS = [
    0.1,
    0.2,
    0.3,
    0.4,
    0.5,
    0.6,
    0.7,
    0.8,
    0.9
]


HOLT_ALPHAS = [
    0.1,
    0.2,
    0.3,
    0.4,
    0.5,
    0.6,
    0.7,
    0.8,
    0.9
]


HOLT_BETAS = [
    0.1,
    0.2,
    0.3,
    0.4,
    0.5,
    0.6,
    0.7,
    0.8,
    0.9
]


def load_dataset(
    scenario_name,
    file_path
):

    if not file_path.exists():

        raise FileNotFoundError(
            f"Dataset not found: "
            f"{file_path}"
        )

    rows = []

    with file_path.open(
        "r",
        encoding="utf-8-sig"
    ) as file:

        reader = csv.DictReader(file)

        for row in reader:

            if row.get("status") != "ok":
                continue

            rtt_value = row.get("rtt_ms")

            if (
                rtt_value is None
                or rtt_value == ""
            ):
                continue

            row["scenario"] = (
                scenario_name
            )

            row["rtt_ms"] = float(
                rtt_value
            )

            rows.append(row)

    if not rows:

        raise RuntimeError(
            f"No valid RTT samples "
            f"in {scenario_name}"
        )

    if (
        "id" in rows[0]
        and rows[0]["id"]
    ):

        rows.sort(
            key=lambda row:
                int(row["id"])
        )

    else:

        rows.sort(
            key=lambda row:
                row["timestamp"]
        )

    return rows


def split_dataset(rows):

    split_index = int(
        len(rows) * TRAIN_RATIO
    )

    return (
        rows[:split_index],
        rows[split_index:]
    )


def calculate_metrics(
    actual_values,
    predicted_values
):

    absolute_errors = []
    squared_errors = []

    for actual, predicted in zip(
        actual_values,
        predicted_values
    ):

        error = actual - predicted

        absolute_errors.append(
            abs(error)
        )

        squared_errors.append(
            error ** 2
        )

    mae = (
        sum(absolute_errors)
        / len(absolute_errors)
    )

    rmse = math.sqrt(
        sum(squared_errors)
        / len(squared_errors)
    )

    return mae, rmse


# --------------------------------------------------
# Basic predictors
# --------------------------------------------------

def predict_last_value(history):

    return history[-1]


def predict_sma(
    history,
    window
):

    selected = history[
        -window:
    ]

    return (
        sum(selected)
        / len(selected)
    )


# --------------------------------------------------
# EWMA
# --------------------------------------------------

def initialize_ewma(
    values,
    alpha
):

    state = values[0]

    for value in values[1:]:

        state = (
            alpha * value
            +
            (1 - alpha)
            * state
        )

    return state


# --------------------------------------------------
# Holt Linear Trend
# --------------------------------------------------

def initialize_holt(
    values,
    alpha,
    beta
):

    if len(values) < 2:

        raise ValueError(
            "Holt requires at least "
            "two samples."
        )

    level = values[1]

    trend = (
        values[1]
        - values[0]
    )

    for actual in values[2:]:

        previous_level = level

        level = (
            alpha * actual
            +
            (1 - alpha)
            * (level + trend)
        )

        trend = (
            beta
            * (level - previous_level)
            +
            (1 - beta)
            * trend
        )

    return level, trend


# --------------------------------------------------
# Training evaluation
# --------------------------------------------------

def evaluate_training_sma(
    training_sets,
    window
):

    actual_values = []
    predictions = []

    for rows in training_sets.values():

        values = [
            row["rtt_ms"]
            for row in rows
        ]

        for index in range(
            1,
            len(values)
        ):

            history = values[:index]

            prediction = predict_sma(
                history,
                window
            )

            actual_values.append(
                values[index]
            )

            predictions.append(
                prediction
            )

    return calculate_metrics(
        actual_values,
        predictions
    )


def evaluate_training_ewma(
    training_sets,
    alpha
):

    actual_values = []
    predictions = []

    for rows in training_sets.values():

        values = [
            row["rtt_ms"]
            for row in rows
        ]

        state = values[0]

        for index in range(
            1,
            len(values)
        ):

            prediction = state

            actual = values[index]

            actual_values.append(
                actual
            )

            predictions.append(
                prediction
            )

            state = (
                alpha * actual
                +
                (1 - alpha)
                * state
            )

    return calculate_metrics(
        actual_values,
        predictions
    )


def evaluate_training_holt(
    training_sets,
    alpha,
    beta
):

    actual_values = []
    predictions = []

    for rows in training_sets.values():

        values = [
            row["rtt_ms"]
            for row in rows
        ]

        if len(values) < 3:
            continue

        level = values[1]

        trend = (
            values[1]
            - values[0]
        )

        for index in range(
            2,
            len(values)
        ):

            prediction = max(
                0.0,
                level + trend
            )

            actual = values[index]

            actual_values.append(
                actual
            )

            predictions.append(
                prediction
            )

            previous_level = level

            level = (
                alpha * actual
                +
                (1 - alpha)
                * (level + trend)
            )

            trend = (
                beta
                * (level - previous_level)
                +
                (1 - beta)
                * trend
            )

    return calculate_metrics(
        actual_values,
        predictions
    )


# --------------------------------------------------
# Parameter selection
# --------------------------------------------------

def choose_best_sma(
    training_sets
):

    best_window = None
    best_mae = float("inf")

    print(
        "\nSelecting global SMA window:"
    )

    for window in SMA_WINDOWS:

        mae, rmse = (
            evaluate_training_sma(
                training_sets,
                window
            )
        )

        print(
            f"window={window}: "
            f"MAE={mae:.4f} ms, "
            f"RMSE={rmse:.4f} ms"
        )

        if mae < best_mae:

            best_mae = mae
            best_window = window

    return best_window


def choose_best_ewma(
    training_sets
):

    best_alpha = None
    best_mae = float("inf")

    print(
        "\nSelecting global EWMA alpha:"
    )

    for alpha in EWMA_ALPHAS:

        mae, rmse = (
            evaluate_training_ewma(
                training_sets,
                alpha
            )
        )

        print(
            f"alpha={alpha}: "
            f"MAE={mae:.4f} ms, "
            f"RMSE={rmse:.4f} ms"
        )

        if mae < best_mae:

            best_mae = mae
            best_alpha = alpha

    return best_alpha


def choose_best_holt(
    training_sets
):

    best_alpha = None
    best_beta = None
    best_mae = float("inf")
    best_rmse = None

    for alpha in HOLT_ALPHAS:

        for beta in HOLT_BETAS:

            mae, rmse = (
                evaluate_training_holt(
                    training_sets,
                    alpha,
                    beta
                )
            )

            if mae < best_mae:

                best_mae = mae
                best_rmse = rmse

                best_alpha = alpha
                best_beta = beta

    print(
        "\nSelected Holt parameters:"
    )

    print(
        f"alpha={best_alpha}, "
        f"beta={best_beta}, "
        f"MAE={best_mae:.4f} ms, "
        f"RMSE={best_rmse:.4f} ms"
    )

    return (
        best_alpha,
        best_beta
    )


# --------------------------------------------------
# Test evaluation
# --------------------------------------------------

def evaluate_scenario(
    scenario_name,
    training_rows,
    test_rows,
    sma_window,
    ewma_alpha,
    holt_alpha,
    holt_beta
):

    history = [
        row["rtt_ms"]
        for row in training_rows
    ]

    ewma_state = initialize_ewma(
        history,
        ewma_alpha
    )

    holt_level, holt_trend = (
        initialize_holt(
            history,
            holt_alpha,
            holt_beta
        )
    )

    results = []

    for row in test_rows:

        actual = row["rtt_ms"]

        last_prediction = (
            predict_last_value(
                history
            )
        )

        sma_prediction = (
            predict_sma(
                history,
                sma_window
            )
        )

        ewma_prediction = (
            ewma_state
        )

        holt_prediction = max(
            0.0,
            holt_level
            + holt_trend
        )

        results.append({

            "scenario":
                scenario_name,

            "timestamp":
                row.get(
                    "timestamp",
                    ""
                ),

            "source_node":
                row.get(
                    "source_node",
                    ""
                ),

            "destination_node":
                row.get(
                    "destination_node",
                    ""
                ),

            "actual_rtt_ms":
                actual,

            "last_value_prediction_ms":
                last_prediction,

            "sma_prediction_ms":
                sma_prediction,

            "ewma_prediction_ms":
                ewma_prediction,

            "holt_prediction_ms":
                holt_prediction
        })


        # Update Last Value / SMA history

        history.append(actual)


        # Update EWMA

        ewma_state = (
            ewma_alpha * actual
            +
            (1 - ewma_alpha)
            * ewma_state
        )


        # Update Holt

        previous_level = (
            holt_level
        )

        holt_level = (
            holt_alpha * actual
            +
            (1 - holt_alpha)
            * (
                holt_level
                + holt_trend
            )
        )

        holt_trend = (
            holt_beta
            * (
                holt_level
                - previous_level
            )
            +
            (1 - holt_beta)
            * holt_trend
        )

    return results


def calculate_method_metrics(
    results,
    field_name
):

    actual = [
        row["actual_rtt_ms"]
        for row in results
    ]

    predicted = [
        row[field_name]
        for row in results
    ]

    return calculate_metrics(
        actual,
        predicted
    )


def save_csv(
    file_path,
    rows
):

    if not rows:
        return

    with file_path.open(
        "w",
        newline="",
        encoding="utf-8"
    ) as file:

        writer = csv.DictWriter(
            file,
            fieldnames=
                rows[0].keys()
        )

        writer.writeheader()
        writer.writerows(rows)


# --------------------------------------------------
# Main
# --------------------------------------------------

def main():

    training_sets = {}
    test_sets = {}

    print(
        "Loading scenario datasets..."
    )

    for (
        scenario_name,
        file_path
    ) in SCENARIOS.items():

        rows = load_dataset(
            scenario_name,
            file_path
        )

        training_rows, test_rows = (
            split_dataset(rows)
        )

        training_sets[
            scenario_name
        ] = training_rows

        test_sets[
            scenario_name
        ] = test_rows

        print(
            f"{scenario_name}: "
            f"total={len(rows)}, "
            f"train={len(training_rows)}, "
            f"test={len(test_rows)}"
        )


    best_sma_window = (
        choose_best_sma(
            training_sets
        )
    )

    print(
        f"\nSelected global SMA window: "
        f"{best_sma_window}"
    )


    best_ewma_alpha = (
        choose_best_ewma(
            training_sets
        )
    )

    print(
        f"\nSelected global EWMA alpha: "
        f"{best_ewma_alpha}"
    )


    (
        best_holt_alpha,
        best_holt_beta
    ) = choose_best_holt(
        training_sets
    )


    all_results = []
    metric_rows = []


    for scenario_name in SCENARIOS:

        scenario_results = (
            evaluate_scenario(
                scenario_name,
                training_sets[
                    scenario_name
                ],
                test_sets[
                    scenario_name
                ],
                best_sma_window,
                best_ewma_alpha,
                best_holt_alpha,
                best_holt_beta
            )
        )

        all_results.extend(
            scenario_results
        )


        methods = [

            (
                "Last Value",
                "last_value_prediction_ms",
                "-"
            ),

            (
                "SMA",
                "sma_prediction_ms",
                f"window={best_sma_window}"
            ),

            (
                "EWMA",
                "ewma_prediction_ms",
                f"alpha={best_ewma_alpha}"
            ),

            (
                "Holt",
                "holt_prediction_ms",
                (
                    f"alpha="
                    f"{best_holt_alpha},"
                    f"beta="
                    f"{best_holt_beta}"
                )
            )
        ]


        print(
            f"\nScenario: "
            f"{scenario_name}"
        )


        for (
            method_name,
            field_name,
            parameter
        ) in methods:

            mae, rmse = (
                calculate_method_metrics(
                    scenario_results,
                    field_name
                )
            )

            metric_rows.append({

                "scenario":
                    scenario_name,

                "method":
                    method_name,

                "parameter":
                    parameter,

                "mae_ms":
                    round(mae, 6),

                "rmse_ms":
                    round(rmse, 6),

                "test_samples":
                    len(
                        scenario_results
                    )
            })

            print(
                f"{method_name}: "
                f"MAE={mae:.4f} ms, "
                f"RMSE={rmse:.4f} ms"
            )


    print(
        "\nOverall test results:"
    )


    overall_methods = [

        (
            "Last Value",
            "last_value_prediction_ms",
            "-"
        ),

        (
            "SMA",
            "sma_prediction_ms",
            f"window={best_sma_window}"
        ),

        (
            "EWMA",
            "ewma_prediction_ms",
            f"alpha={best_ewma_alpha}"
        ),

        (
            "Holt",
            "holt_prediction_ms",
            (
                f"alpha="
                f"{best_holt_alpha},"
                f"beta="
                f"{best_holt_beta}"
            )
        )
    ]


    for (
        method_name,
        field_name,
        parameter
    ) in overall_methods:

        mae, rmse = (
            calculate_method_metrics(
                all_results,
                field_name
            )
        )

        metric_rows.append({

            "scenario":
                "overall",

            "method":
                method_name,

            "parameter":
                parameter,

            "mae_ms":
                round(mae, 6),

            "rmse_ms":
                round(rmse, 6),

            "test_samples":
                len(all_results)
        })

        print(
            f"{method_name}: "
            f"MAE={mae:.4f} ms, "
            f"RMSE={rmse:.4f} ms"
        )


    predictions_file = (
        OUTPUT_DIR
        / "scenario_predictions.csv"
    )

    metrics_file = (
        OUTPUT_DIR
        / "scenario_metrics.csv"
    )


    save_csv(
        predictions_file,
        all_results
    )

    save_csv(
        metrics_file,
        metric_rows
    )


    print(
        "\nSaved predictions to:"
    )

    print(predictions_file)

    print(
        "\nSaved metrics to:"
    )

    print(metrics_file)


if __name__ == "__main__":
    main()