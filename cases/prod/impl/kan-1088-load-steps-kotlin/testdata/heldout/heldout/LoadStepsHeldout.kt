package heldout

import com.gymie.workout.core.domain.progression.LoadSteps
import java.math.BigDecimal
import kotlin.system.exitProcess

private val fixed: LoadSteps = LoadSteps.Fixed(BigDecimal("2.5"))

/** 1, 2, 2.5, 3, 4, 5, 6, 7, 7.5, 8, 9, 10, then 12.5 to 50 in steps of 2.5. */
private val listed: LoadSteps =
    LoadSteps.Listed(
        listOf("1", "2", "2.5", "3", "4", "5", "6", "7", "7.5", "8", "9", "10").map(::BigDecimal) +
            (5..20).map { BigDecimal("2.5").multiply(BigDecimal(it)) },
    )

private var failures = 0

/** Prints every failed check and exits 1 when there is one. */
fun main() {
    expect("Listed.up", listed::up, "14" to "15", "55" to "55", "50" to "50", "0.5" to "1", "10" to "12.5", "2" to "2.5")
    expect("Listed.down", listed::down, "12.5" to "10", "14" to "12.5", "55" to "50", "1" to "1")
    expect("Listed.roundDown", listed::roundDown, "31" to "30", "30" to "30", "0.5" to "1")
    expect("Listed.roundUp", listed::roundUp, "31" to "32.5", "30" to "30", "0.5" to "1", "50" to "50", "55" to "55")

    expect("Fixed.up", fixed::up, "60" to "62.5", "51" to "53.5")
    expect("Fixed.down", fixed::down, "60" to "57.5", "1" to "0")
    expect("Fixed.roundDown", fixed::roundDown, "51" to "50", "50" to "50")
    expect("Fixed.roundUp", fixed::roundUp, "51" to "52.5", "50" to "50", "0" to "0")

    if (failures > 0) {
        println("$failures checks failed")
        exitProcess(1)
    }
    println("all checks passed")
}

private fun expect(
    name: String,
    function: (BigDecimal) -> BigDecimal,
    vararg cases: Pair<String, String>,
) {
    for ((weight, want) in cases) {
        val got = function(BigDecimal(weight))
        if (got.compareTo(BigDecimal(want)) != 0) {
            failures++
            println("$name($weight) = ${got.toPlainString()}, want $want")
        }
    }
}
